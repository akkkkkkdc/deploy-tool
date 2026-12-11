package deploy

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ─── 构建失败诊断 ────────────────────────────────────────────────────────────
//
// 用户 12-11：打包失败了，但「不知道是哪里出问题」——
// Maven 刷几千行输出，真正的错误混在中间，一行一行翻要好几分钟。
//
// 这里做的事：把几千行输出压成**三段能立刻看懂的话**：
//  1. 失败在哪个阶段（主代码编译 / 测试代码编译 / 资源处理 / 打包 …）；
//  2. 错误集中在哪几个文件、哪几行（带路径和行号，能直接跳过去）；
//  3. 这是**哪一类**问题，以及对应的处理办法（内置知识点）。
//
// 知识点写得通用，不含任何具体工程/公司/服务器信息 ——
// 它要能对任何 Maven 工程说话，而不是只对某一个人有用。

// DiagItem 一条编译错误。
type DiagItem struct {
	// File 出错的文件（绝对路径）。
	File string `json:"file"`
	// Line 行号（0 = 没解析出来）。
	Line int `json:"line"`
	// Col 列号（0 = 没解析出来）。
	Col int `json:"col"`
	// Msg 错误正文。
	Msg string `json:"msg"`
	// Kind 错误类别（constructor / symbol / package / type / …）。
	Kind string `json:"kind"`
	// Detail 错误下面的补充行（「需要: …」「找到: …」这类）。
	Detail []string `json:"detail,omitempty"`
}

// DiagFile 错误集中出现的文件。
type DiagFile struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
	Lines []int  `json:"lines,omitempty"`
}

// DiagKB 一条内置知识点。
type DiagKB struct {
	// Title 知识点标题（一句话说清是什么问题）。
	Title string `json:"title"`
	// Why 为什么会出现这个情况。
	Why string `json:"why"`
	// How 怎么办（一条一条做）。
	How []string `json:"how,omitempty"`
}

// BuildDiag 一次构建失败的诊断结论。
type BuildDiag struct {
	// Stage 失败阶段标识（compile / testCompile / resources / package / …）。
	Stage string `json:"stage"`
	// StageText 阶段的中文说明。
	StageText string `json:"stageText"`
	// ErrorCount Maven 报出的错误总数（0 = 没抓到具体数字）。
	ErrorCount int `json:"errorCount"`
	// Files 错误集中出现的文件（按错误数从多到少）。
	Files []DiagFile `json:"files"`
	// Items 关键错误条目（按出现顺序，去重后）。
	Items []DiagItem `json:"items"`
	// Hints 通用建议。
	Hints []string `json:"hints"`
	// Knowledge 命中的内置知识点。
	Knowledge []DiagKB `json:"knowledge"`
}

// ── 解析用的正则 ─────────────────────────────────────────────────────────────

var (
	// 插件执行行：[INFO] --- maven-compiler-plugin:3.8.1:compile (default-compile) @ x ---
	reMavenGoal = regexp.MustCompile(`---\s+[a-zA-Z0-9-]+-plugin:[^:]+:([A-Za-z0-9]+)\s+\(`)
	// 失败行：[ERROR] Failed to execute goal maven-compiler-plugin:3.8.1:testCompile (...) on project x: ...
	reFailedGoal = regexp.MustCompile(`Failed to execute goal\s+([A-Za-z0-9-]+-plugin):[^:]*:([A-Za-z0-9]+)`)
	// 定位行：/path/File.java:[246,16] 错误正文
	reErrLocation = regexp.MustCompile(`^(.*):\[(\d+),(\d+)\]\s*(.*)$`)
	// 错误计数：[INFO] 8 errors
	reErrCount = regexp.MustCompile(`^\[INFO\]\s+(\d+)\s+errors?\b`)
	// 依赖问题
	reResolveFail = regexp.MustCompile(`Could not resolve dependencies|Failed to read artifact descriptor|Could not transfer artifact`)
	// 没产出 jar
	reNoArtifact = regexp.MustCompile(`did not assign a file to the build artifact`)
)

// AnalyzeBuildFailure 从 Maven 输出里提炼失败原因。
//
// lines 是**已经解码好的**输出行（见 decodeConsoleLine）。
// 返回 nil 表示这一段输出里看不出失败在哪（那就别硬编诊断）。
func AnalyzeBuildFailure(lines []string) *BuildDiag {
	if len(lines) == 0 {
		return nil
	}

	var (
		items     []DiagItem
		seen      = map[string]bool{}
		lastGoal  string
		failGoal  string
		errCount  int
		otherFail bool
	)

	for i := 0; i < len(lines); i++ {
		ln := lines[i]
		// 构建成功了就没什么好诊断的（这一段只会在失败时传进来，
		// 但保险起见：成功输出里也可能有插件执行行，别误判）。
		if strings.Contains(ln, "BUILD SUCCESS") {
			return nil
		}
		if m := reMavenGoal.FindStringSubmatch(ln); m != nil {
			lastGoal = m[1]
		}
		if m := reFailedGoal.FindStringSubmatch(ln); m != nil {
			failGoal = m[2]
		}
		if m := reErrCount.FindStringSubmatch(strings.TrimSpace(ln)); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > errCount {
				errCount = n
			}
		}
		if reResolveFail.MatchString(ln) {
			otherFail = true
		}
		if reNoArtifact.MatchString(ln) {
			otherFail = true
		}

		trimmed := strings.TrimSpace(ln)
		if !strings.HasPrefix(trimmed, "[ERROR]") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "[ERROR]"))
		if rest == "" {
			continue
		}
		m := reErrLocation.FindStringSubmatch(rest)
		if m == nil {
			continue
		}
		item := DiagItem{
			File: m[1],
			Line: atoiOr(m[2], 0),
			Col:  atoiOr(m[3], 0),
			Msg:  strings.TrimSpace(m[4]),
		}
		item.Kind = classifyDiag(item.Msg)
		// 同一句错误 javac 会打印两遍（错误清单 + 失败摘要）—— 按位置去重。
		key := fmt.Sprintf("%s|%d|%d|%s", item.File, item.Line, item.Col, item.Msg)
		if seen[key] {
			continue
		}
		seen[key] = true

		// 错误下面的补充行（Maven 多行消息只给第一行加 [ERROR] 前缀）：
		//   需要: 无参
		//   找到: com.x.A,com.x.B
		for j := i + 1; j < len(lines); j++ {
			nx := strings.TrimSpace(lines[j])
			if nx == "" || strings.HasPrefix(nx, "[") {
				break
			}
			item.Detail = append(item.Detail, nx)
			i = j
		}
		items = append(items, item)
	}

	// 一条编译错误都没抓到，但确实 BUILD FAILURE —— 至少把阶段给出去。
	if len(items) == 0 && !otherFail && failGoal == "" && lastGoal == "" {
		return nil
	}

	d := &BuildDiag{
		Stage:      stageOf(failGoal, lastGoal, otherFail),
		ErrorCount: errCount,
		Items:      items,
	}
	d.StageText = stageText(d.Stage)
	d.Files = groupFiles(items)
	if d.ErrorCount < len(items) {
		d.ErrorCount = len(items)
	}
	d.Knowledge = knowledgeFor(d.Stage, items)
	d.Hints = hintsFor(d.Stage, items)
	return d
}

// stageOf 判定失败发生在哪个阶段。
func stageOf(failGoal, lastGoal string, otherFail bool) string {
	goal := failGoal
	if goal == "" {
		goal = lastGoal
	}
	switch goal {
	case "compile":
		return "compile"
	case "testCompile":
		return "testCompile"
	case "resources", "copy-resources", "filter":
		return "resources"
	case "package":
		return "package"
	case "jar", "war", "repackage":
		return "artifact"
	case "surefire", "test":
		return "test"
	case "install", "deploy":
		return "install"
	}
	if otherFail {
		return "deps"
	}
	return "unknown"
}

// stageText 阶段的中文说明 —— 顺带把「主代码过了、卡在测试代码」这种
// 最省事的结论直接写出来。
func stageText(stage string) string {
	switch stage {
	case "compile":
		return "主代码编译失败（src/main 下的代码编译不过）"
	case "testCompile":
		return "测试代码编译失败 —— 主代码已经编译通过了，卡住的是 src/test 下的测试代码"
	case "resources":
		return "资源处理失败（src/main/resources 里的文件没处理成功）"
	case "package":
		return "打包阶段失败"
	case "artifact":
		return "生成 jar/war 包失败"
	case "test":
		return "测试执行失败（代码编译通过了，是测试跑挂了）"
	case "deps":
		return "依赖拉取失败 —— 跟你的代码无关，是网络或私服的问题"
	case "install":
		return "安装/发布阶段失败"
	}
	return "构建失败（没能确定具体是哪个插件）"
}

// classifyDiag 判断错误属于哪一类。
//
// 中文与英文两种措辞都认 —— 换个 JDK 或换个 locale，措辞就变了。
func classifyDiag(msg string) string {
	m := msg
	low := strings.ToLower(m)
	switch {
	case strings.Contains(m, "无法将") && strings.Contains(m, "构造器"),
		strings.Contains(low, "constructor") && strings.Contains(low, "cannot be applied"):
		return "constructor"
	case strings.Contains(m, "找不到符号"), strings.Contains(low, "cannot find symbol"):
		return "symbol"
	case strings.Contains(m, "程序包") && strings.Contains(m, "不存在"),
		strings.Contains(low, "package") && strings.Contains(low, "does not exist"):
		return "package"
	case strings.Contains(m, "不兼容的类型"), strings.Contains(low, "incompatible types"):
		return "type"
	case strings.Contains(m, "已在类") || strings.Contains(low, "already defined"),
		strings.Contains(m, "已经定义"):
		return "duplicate"
	case strings.Contains(low, "has private access"), strings.Contains(m, "是私有的"):
		return "access"
	case strings.Contains(m, "方法") && strings.Contains(m, "覆盖"),
		strings.Contains(low, "overrides") && strings.Contains(low, "does not override"):
		return "override"
	case strings.Contains(m, "内存不足"), strings.Contains(low, "java heap space"),
		strings.Contains(low, "metaspace"), strings.Contains(low, "gc overhead limit"):
		return "oom"
	case strings.Contains(m, "注解") && strings.Contains(m, "不适用"):
		return "annotation"
	}
	return "other"
}

// groupFiles 把错误按文件归拢，按错误数从多到少排。
func groupFiles(items []DiagItem) []DiagFile {
	type acc struct {
		count int
		lines []int
	}
	byFile := map[string]*acc{}
	for _, it := range items {
		if it.File == "" {
			continue
		}
		a := byFile[it.File]
		if a == nil {
			a = &acc{}
			byFile[it.File] = a
		}
		a.count++
		if it.Line > 0 {
			a.lines = append(a.lines, it.Line)
		}
	}
	out := make([]DiagFile, 0, len(byFile))
	for path, a := range byFile {
		sort.Ints(a.lines)
		// 同一行报多次只留一次。
		uniq := a.lines[:0]
		for i, l := range a.lines {
			if i == 0 || l != uniq[len(uniq)-1] {
				uniq = append(uniq, l)
			}
		}
		out = append(out, DiagFile{Path: path, Count: a.count, Lines: uniq})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// atoiOr 解析整数，失败返回 def。
func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}

// baseName 取文件名（诊断里路径太长，文件名更好认）。
func baseName(p string) string {
	return filepath.Base(strings.ReplaceAll(p, "\\", "/"))
}

// ─── 内置知识点 ──────────────────────────────────────────────────────────────
//
// 每一���都是「这类错误长什么样 + 为什么 + 怎么办」。
// 写得通用：任何 Maven 工程都适用，不含任何具体工程/公司/服务器信息。

// kindsOf 统计各类错误出现了多少次。
func kindsOf(items []DiagItem) map[string]int {
	m := map[string]int{}
	for _, it := range items {
		m[it.Kind]++
	}
	return m
}

// knowledgeFor 按阶段与错误类别挑出要展示的知识点。
func knowledgeFor(stage string, items []DiagItem) []DiagKB {
	kinds := kindsOf(items)
	var out []DiagKB

	// 阶段本身的知识点（最多一条）。
	switch stage {
	case "testCompile":
		out = append(out, DiagKB{
			Title: "卡在「测试代码编译」，不是主代码",
			Why: "编译顺序是先编主代码、再编测试代码。主代码这一关已经过了，" +
				"挂掉的是 src/test 下的测试代码；测试代码不会进 jar 包。",
			How: []string{
				"点上面第一个错误的「文件:行号」，直接跳到出错的测试代码",
				"急着发版：全局设置 → Maven 构建方式 → 勾上「连测试源码都不编译（-Dmaven.test.skip）」",
				"jar 内容不受影响（测试代码本来就不进包）",
				"注意：如果工程要产出 test-jar，跳过测试编译会让构建失败（找不到 target/test-classes）",
			},
		})
	case "compile":
		out = append(out, DiagKB{
			Title: "卡在「主代码编译」",
			Why: "src/main 下的代码编译不过 —— 改完代码再打包就行了。",
			How: []string{
				"先修第一个错误：后面的错误多半是它的连锁反应",
				"如果 IDE 里能编译、命令行不行，多半是 IDE 用了别的 JDK 或别的 Maven 参数",
			},
		})
	case "resources":
		out = append(out, DiagKB{
			Title: "卡在「资源处理」",
			Why: "src/main/resources 里的文件没处理成功（编码、占位符、filtering）。",
			How: []string{
				"检查资源文件里的 ${...} 占位符是不是缺了默认值",
				"确认文件编码与 pom 里 resource 的 encoding 配置一致（中文工程常见坑）",
			},
		})
	case "test":
		out = append(out, DiagKB{
			Title: "卡在「测试执行」",
			Why: "代码编译通过了，是测试跑挂了（断言失败、依赖外部服务）。" +
				"本工具默认带 -DskipTests，本来就不跑测试 —— 出现这一段说明构建参数被改过。",
			How: []string{
				"看失败的是哪个测试用例",
				"确认全局设置里没有被人改过 Maven 参数",
			},
		})
	case "deps":
		out = append(out, DiagKB{
			Title: "依赖拉不下来",
			Why: "Maven 从仓库（中央仓库或你们公司的私服）下载依赖失败 —— 跟你的代码无关。",
			How: []string{
				"检查网络/代理，以及 settings.xml 里的私服镜像配置",
				"本地仓库缺包时，先在 IDE 里单独刷新一次依赖，让它把包拉全",
				"依赖了 SNAPSHOT 但仓库里没有这个版本 —— 确认版本号对不对",
			},
		})
	}

	// 按错误类别挑知识点。
	if kinds["constructor"] > 0 {
		out = append(out, DiagKB{
			Title: "构造器对不上：被 new 的那个类没有这个构造器了",
			Why: "类里加了 final 字段、或注入了新依赖之后，编译器不再生成无参构造器；" +
				"代码里还在 new Xxx() 就报「无法将 Xxx 应用于构造器」。",
			How: []string{
				"看错误下面的「需要: …」「找到: …」两行 —— 「找到」那一串参数就是现在真实的构造器",
				"改测试：别手动 new 了，改用 Spring 注入（@Autowired / @Resource）",
				"或者在测试配置类里按新参数手动 new 出来",
			},
		})
	}
	if kinds["symbol"] > 0 {
		out = append(out, DiagKB{
			Title: "找不到符号：类、方法或字段的名字/签名变了",
			Why: "javac 在当前 classpath 里找不到这个名字 —— 可能是依赖没进来，也可能是名字改了。",
			How: []string{
				"看错误下面的「符号: 类 X」还是「符号: 方法 x.y(...)」：",
				"  · 类找不到 → 依赖没进来（pom 少 dependency，或依赖模块不在本次构建范围）",
				"  · 方法找不到 → 方法改名或参数变了，按现在的签名改调用方",
				"  · 字段找不到 → 字段被改名/挪走了",
			},
		})
	}
	if kinds["package"] > 0 {
		out = append(out, DiagKB{
			Title: "程序包不存在：依赖没进 classpath",
			Why: "import 的那个包这次构建里根本不存在。",
			How: []string{
				"确认 pom 里有对应的 dependency，scope 不能是 test（主代码要用）",
				"多模块工程确认目标模块在本次构建范围里（-pl / -am）",
				"依赖的是本工程其它模块时，先把那个模块 install 到本地仓库",
			},
		})
	}
	if kinds["type"] > 0 {
		out = append(out, DiagKB{
			Title: "类型不兼容",
			Why: "两边的类型对不上 —— 常见于接口改了返回值、枚举换了、集合类型变了。",
			How: []string{
				"按错误里给的「需要: …」「找到: …」把两边改成同一个类型",
				"接口返回值变了的话，改调用方或加一层转换",
			},
		})
	}
	if kinds["override"] > 0 {
		out = append(out, DiagKB{
			Title: "方法覆盖签名不对",
			Why: "@Override 的方法签名和父类/接口里的对不上。",
			How: []string{"把参数类型和返回值改成父类/接口里的那个", "必要时用 @Override 标注，编译器会直接告诉你该改成什么"},
		})
	}
	if kinds["duplicate"] > 0 {
		out = append(out, DiagKB{
			Title: "重复定义",
			Why: "同一个类/方法定义了两次（常见于改包名后旧文件没删）。",
			How: []string{"删掉多余的那份，或改包名", "IDE 里搜一下同名类确认是不是有残留"},
		})
	}
	if kinds["access"] > 0 {
		out = append(out, DiagKB{
			Title: "访问权限不够",
			Why: "要用的成员是 private / 包级，当前代码访问不到。",
			How: []string{"把成员改成 public/protected，或加一个对外的访问方法"},
		})
	}
	if kinds["oom"] > 0 {
		out = append(out, DiagKB{
			Title: "编译内存不够",
			Why: "javac 需要的堆超出了默认分配（大工程常见）。",
			How: []string{
				"设置环境变量 MAVEN_OPTS=-Xmx2048m（大工程给 4g）",
				"多模块工程可以并行编译：设置里打开「并行构建」（-T 1C）",
			},
		})
	}
	return out
}

// hintsFor 给几句通用建议。
func hintsFor(stage string, items []DiagItem) []string {
	hints := []string{
		"javac 报的错有先后：先修第一个错误，后面多半是它的连锁反应。",
	}
	if stage == "testCompile" {
		hints = append(hints,
			"jar 包里不含测试代码 —— 测试代码编译不过，不影响发版内容。")
	}
	if len(items) > 0 {
		hints = append(hints,
			"错误里的路径是绝对路径，可以直接在 IDE 里打开定位。")
	}
	hints = append(hints,
		"「N errors」不是问题总数 —— javac 一次最多报 100 个，修完第一个可能少一大半。")
	return hints
}

// Summary 一句话结论（失败提示用）。
func (d *BuildDiag) Summary() string {
	if d == nil {
		return ""
	}
	parts := []string{d.StageText}
	if d.ErrorCount > 0 {
		parts = append(parts, fmt.Sprintf("%d 个错误", d.ErrorCount))
	}
	if len(d.Files) > 0 {
		parts = append(parts, fmt.Sprintf("涉及 %d 个文件", len(d.Files)))
	}
	return strings.Join(parts, "，")
}

// Format 把诊断排成若干行，输出到部署日志里。
//
// 日志里也留一份，是有意的：卡片看得快，日志能复制、能导出、能搜。
func (d *BuildDiag) Format() []string {
	if d == nil {
		return nil
	}
	out := []string{"──────── 构建失败诊断 ────────"}
	out = append(out, "阶段："+d.StageText)
	if d.ErrorCount > 0 {
		out = append(out, fmt.Sprintf("错误：%d 个", d.ErrorCount))
	}
	if len(d.Files) > 0 {
		out = append(out, "涉及文件：")
		for _, f := range d.Files {
			line := fmt.Sprintf("  · %s（%d 处", baseName(f.Path), f.Count)
			if len(f.Lines) > 0 {
				line += "，行 " + joinInts(f.Lines)
			}
			out = append(out, line+")")
			out = append(out, "    "+f.Path)
		}
	}
	if len(d.Items) > 0 {
		out = append(out, "关键错误：")
		for i, it := range d.Items {
			if i >= 8 {
				out = append(out, fmt.Sprintf("  …… 还有 %d 条", len(d.Items)-i))
				break
			}
			loc := it.File
			if it.Line > 0 {
				loc = fmt.Sprintf("%s:%d", loc, it.Line)
			}
			out = append(out, fmt.Sprintf("  %d. %s %s", i+1, loc, it.Msg))
			for _, dt := range it.Detail {
				out = append(out, "     "+dt)
			}
		}
	}
	if len(d.Knowledge) > 0 {
		out = append(out, "知识点：")
		for _, kb := range d.Knowledge {
			out = append(out, "  · "+kb.Title)
			if kb.Why != "" {
				out = append(out, "    "+kb.Why)
			}
			for _, h := range kb.How {
				out = append(out, "    - "+h)
			}
		}
	}
	if len(d.Hints) > 0 {
		out = append(out, "建议：")
		for _, h := range d.Hints {
			out = append(out, "  · "+h)
		}
	}
	out = append(out, "────────────────────────────")
	return out
}

// joinInts 把行号列表拼成「12, 18, 25」。
func joinInts(ns []int) string {
	parts := make([]string, 0, len(ns))
	for _, n := range ns {
		parts = append(parts, strconv.Itoa(n))
	}
	return strings.Join(parts, ", ")
}
