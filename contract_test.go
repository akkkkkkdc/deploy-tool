package main

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"deploytool/internal/deploy"
	"deploytool/internal/gitx"
	"deploytool/internal/store"
)

// TestFrontendContract 前后端 JSON 字段契约。
//
// 后端结构体少写一个 json tag，编译器、go vet、tsc 全都发现不了：
// 前端按约定的小驼峰取字段，拿到的是 undefined，界面上那个输入框直接空掉。
// 这种问题只有跑整套 UIA 才看得出来（v29 就是这么抓到 probePort 的）。
//
// 这里直接从 frontend/src/types.ts 里读出每个 interface 的字段名，
// 和后端结构体 marshal 出来的 key 集合做**双向**比对：
//   - TS 有、JSON 没有 → tag 丢了或字段没暴露
//   - JSON 有、TS 没有 → 前端没接这个字段（白传）
//
// 两边都改了字段却忘了改另一边时，这里会红。
const typesTS = "frontend/src/types.ts"

var (
	ifaceRe = regexp.MustCompile(`^export interface ([A-Za-z_][A-Za-z0-9_]*)\s*\{`)
	fieldRe = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\??\s*:`)
)

// parseTSInterfaces 从 types.ts 里抽出 `export interface X { ... }` 的字段名。
//
// 只认 interface，不认 `export type` —— union / 字面量类型不是后端结构体的映射。
// 字段行必须形如 `  name: T` 或 `  name?: T`；注释行以 `/` 或 `*` 开头，不会被误匹配。
func parseTSInterfaces(t *testing.T) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(typesTS)
	if err != nil {
		t.Fatalf("读不到 %s（测试的工作目录是包所在目录）：%v", typesTS, err)
	}
	out := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if cur == "" {
			if m := ifaceRe.FindStringSubmatch(line); m != nil {
				cur = m[1]
				out[cur] = nil
			}
			continue
		}
		if strings.HasPrefix(line, "}") {
			cur = ""
			continue
		}
		if m := fieldRe.FindStringSubmatch(line); m != nil {
			out[cur] = append(out[cur], m[1])
		}
	}
	return out
}

// jsonKeys marshal 一个结构体并返回它实际吐给前端的 key（排序后）。
func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T 失败：%v", v, err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal %T 失败：%v", v, err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func diff(a, b []string) []string {
	set := make(map[string]bool, len(b))
	for _, s := range b {
		set[s] = true
	}
	var out []string
	for _, s := range a {
		if !set[s] {
			out = append(out, s)
		}
	}
	return out
}

func TestFrontendContract(t *testing.T) {
	ts := parseTSInterfaces(t)

	cases := []struct {
		iface string // frontend/src/types.ts 里的 interface 名
		value any    // 后端返回给前端的结构体（零值即可，只看 key）
	}{
		{"Server", store.Server{}},
		{"AppItem", store.App{}},
		{"Settings", store.Settings{}},
		{"HistoryItem", store.HistoryItem{}},
		{"HostKey", store.HostKey{}},
		{"Group", store.Group{}},
		{"JarVersion", deploy.JarVersion{}},
		{"RemoteLogFile", deploy.RemoteLogFile{}},
		{"RemoteLogContent", deploy.RemoteLogContent{}},
		{"RemoteProcessStatus", deploy.RemoteProcessStatus{}},
		{"RemoteFacts", deploy.RemoteFacts{}},
		{"PortCheck", deploy.PortCheck{}},
		{"BranchInfo", gitx.RepoInfo{}},
		{"GitBranch", gitx.Branch{}},
		{"BranchCheck", BranchCheck{}},
		{"ImportSummary", ImportSummary{}},
	}

	for _, c := range cases {
		t.Run(c.iface, func(t *testing.T) {
			want, ok := ts[c.iface]
			if !ok {
				t.Fatalf("%s 里找不到 `export interface %s` —— 接口改名了？", typesTS, c.iface)
			}
			got := jsonKeys(t, c.value)

			// TS 里有、JSON 里没有：tag 丢了 / 字段没暴露
			if missing := diff(want, got); len(missing) > 0 {
				t.Errorf("%T 少了前端要的字段 %v —— 是不是 json tag 丢了？\n  TS: %v\n  JSON: %v",
					c.value, missing, want, got)
			}
			// JSON 里有、TS 里没有：前端没接这个字段
			if extra := diff(got, want); len(extra) > 0 {
				t.Errorf("%T 多出前端没有的字段 %v —— 前端 types.ts 忘了加？\n  TS: %v\n  JSON: %v",
					c.value, extra, want, got)
			}
		})
	}
}

// TestFrontendContractCatchesDroppedTag 自检：把 tag 丢掉这种错误确实能被抓出来。
//
// 没有这条，解析正则写错导致「两边都是空」时测试会假绿。
func TestFrontendContractCatchesDroppedTag(t *testing.T) {
	// 故意构造一个少了 tag 的结构体，验证 jsonKeys 吐的是 Go 字段名
	type broken struct {
		ProbePort int // 没有 json tag
	}
	got := jsonKeys(t, broken{})
	if len(got) != 1 || got[0] != "ProbePort" {
		t.Fatalf("没有 tag 的字段应当以 Go 字段名出现，实际 %v", got)
	}
	// 而前端要的是 probePort —— 这正是 diff 会报出来的差异
	if len(diff([]string{"probePort"}, got)) != 1 {
		t.Fatal("丢 tag 的字段应当被 diff 判成缺失")
	}
}
