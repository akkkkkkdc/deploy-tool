package deploy

import (
	"strings"
	"testing"
)

// TestRestoreRemoteJarRejectsBadVersion 版本名必须挡住命令注入。
//
// 版本名来自远端 `ls` 的输出，但仍然要当不可信输入处理 —— 远端目录里的文件名
// 完全可以是别人放的。这条防线在碰 SSH 之前就返回，所以可以直接用 nil 连接测：
// 只要某个名字被放行，函数就会往下走到 conn.ExecCapture 而 panic，
// 也就是说「没 panic」本身就是「被拦住了」的证据。
func TestRestoreRemoteJarRejectsBadVersion(t *testing.T) {
	bad := []string{
		"",    // 空
		"   ", // 只有空白（TrimSpace 后为空）
		"..",  // 父目录
		"../../etc/passwd",
		"a/b", // 路径分隔
		`a\b`,
		"a b", // 空白
		"a\tb",
		"a\nb",
		"a\rb",
		"a;b", // 命令分隔
		"a&b",
		"a|b",
		"a<b",
		"a>b",
		"a(b",
		"a)b",
		"a$b",  // 变量展开
		"a`b`", // 命令替换
		"a'b",  // 破单引号
		`a"b`,
		"a;rm -rf /", // 典型注入载荷
		"$(rm -rf /)",
		"`rm -rf /`",
	}

	for _, v := range bad {
		v := v
		// 判据用错误文案，不用「没 panic」：
		// sshx.Conn.ExecCapture 目前第一行就是 c.client.NewSession()，nil 连接确实会 panic，
		// 但那是别的包的实现细节 —— 哪天给它加个 nil 检查，这条测试就悄悄失效了。
		// 下面两个文案只可能来自防线本身。
		want := "历史版本名不合法"
		if strings.TrimSpace(v) == "" {
			want = "没有指定要回滚到哪个版本"
		}
		t.Run(v, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("版本名 %q 没被拦下，已经走到 SSH 调用（panic: %v）", v, r)
				}
			}()
			err := restoreRemoteJar(nil, "/home/wy/app", "app.jar", v)
			if err == nil {
				t.Fatalf("版本名 %q 应当被拒绝，却返回 nil", v)
			}
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("版本名 %q 应当被防线拦下（期望文案含 %q），实际错误：%v", v, want, err)
			}
		})
	}
}

// TestShQuote shell 引用：单引号包裹，内部单引号转成 '\”。
//
// jarhistory.go 拼的脚本里有 rm -f 和 mv，路径里带一个引号没转义就是
// 「删错文件」级别的事故，所以这里把结果逐字节钉住。
func TestShQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"abc", `'abc'`},
		{"", `''`},
		{"/home/wy/app", `'/home/wy/app'`},
		{"a b", `'a b'`},
		{"a'b", `'a'\''b'`},
		{"'; rm -rf /; '", `''\''; rm -rf /; '\'''`},
		{"$HOME", `'$HOME'`},
		{"`id`", "'`id`'"},
	}
	for _, c := range cases {
		if got := shQuote(c.in); got != c.want {
			t.Errorf("shQuote(%q) = %s，期望 %s", c.in, got, c.want)
		}
	}
}

// TestShQuoteNeverLeavesUnpairedQuote 任何输入都不能让结果里留下未配对的单引号 ——
// 也就是注入者没法靠输入把外层引号提前闭合。
func TestShQuoteNeverLeavesUnpairedQuote(t *testing.T) {
	inputs := []string{
		"'", "''", "'''", "a'", "'a", "a''b", `'"`, "'\"", "'; id; '",
	}
	for _, in := range inputs {
		got := shQuote(in)
		// 把转义序列 '\'' 全部去掉，剩下的单引号必须是偶数个
		stripped := got
		for {
			next := strings.ReplaceAll(stripped, `'\''`, "")
			if next == stripped {
				break
			}
			stripped = next
		}
		if n := strings.Count(stripped, "'"); n%2 != 0 {
			t.Errorf("shQuote(%q) = %s，去掉转义后单引号 %d 个（奇数 = 有引号没闭合）", in, got, n)
		}
	}
}
