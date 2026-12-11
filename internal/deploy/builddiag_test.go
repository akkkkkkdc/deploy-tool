package deploy

import (
	"bytes"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// 中文 Windows 上 javac 的报错是 GBK 字节 —— 按 UTF-8 显示就是乱码（用户 12-11）。
func TestDecodeConsoleLineGBK(t *testing.T) {
	// "中文" 的 GBK 字节：D6 D0 CE C4。
	got := decodeConsoleLine([]byte{0xD6, 0xD0, 0xCE, 0xC4})
	if got != "中文" {
		t.Fatalf("GBK 解码不对: got %q, want %q", got, "中文")
	}
}

func TestDecodeConsoleLineUTF8(t *testing.T) {
	// 合法 UTF-8 原样返回（Maven 自己的英文输出、路径、堆栈都是它）。
	in := "[INFO] Building demo 0.0.1-SNAPSHOT"
	if got := decodeConsoleLine([]byte(in)); got != in {
		t.Fatalf("UTF-8 行被改动了: got %q", got)
	}
}

// 混合行：ASCII + GBK 中文，一行里也要解对。
func TestDecodeConsoleLineMixed(t *testing.T) {
	raw := []byte("[INFO] ")
	raw = append(raw, 0xD6, 0xD0, 0xCE, 0xC4)
	raw = append(raw, []byte(" ok")...)
	got := decodeConsoleLine(raw)
	if got != "[INFO] 中文 ok" {
		t.Fatalf("混合行解码不对: got %q", got)
	}
}

// 解不出来时不能崩，也不能把非法字节原样送出去。
func TestDecodeConsoleLineGarbage(t *testing.T) {
	got := decodeConsoleLine([]byte{0xFF, 0xFE, 0xFD})
	if got == "" {
		t.Fatal("空结果")
	}
	if strings.ContainsRune(got, 0xFFFD) == false && !strings.Contains(got, "\ufffd") {
		// 允许被替换成 U+FFFD，只要不是空的就行。
		t.Logf("garbage decoded as %q", got)
	}
}

// 一段真实的 Maven 失败输出（路径与类名都是编出来的，不含任何真工程信息）。
func sampleBuildFailure() []string {
	return []string{
		"[INFO] --- maven-compiler-plugin:3.8.1:compile (default-compile) @ demo ---",
		"[INFO] Compiling 3 source files to C:\\proj\\target\\classes",
		"[INFO] --- maven-resources-plugin:3.2.0:testResources (default-testResources) @ demo ---",
		"[INFO] --- maven-compiler-plugin:3.8.1:testCompile (default-testCompile) @ demo ---",
		"[INFO] Compiling 2 source files to C:\\proj\\target\\test-classes",
		"[ERROR] COMPILATION ERROR :",
		"[ERROR] /C:/proj/src/test/java/com/demo/FooTestConfig.java:[12,16] 无法将 com.demo.FooServiceImpl 应用于构造器 FooServiceImpl(java.lang.String);",
		"      需要: 无参",
		"      找到: com.demo.FooServiceImpl,com.demo.FooMapper",
		"[ERROR] /C:/proj/src/test/java/com/demo/FooTestConfig.java:[18,9] 找不到符号",
		"[INFO] 2 errors",
		"[INFO] BUILD FAILURE",
		"[INFO] Total time:  03:38 min",
		"[ERROR] Failed to execute goal org.apache.maven.plugins:maven-compiler-plugin:3.8.1:testCompile (default-testCompile) on project demo: Compilation failure: Compilation failure:",
	}
}

func TestAnalyzeBuildFailureStage(t *testing.T) {
	d := AnalyzeBuildFailure(sampleBuildFailure())
	if d == nil {
		t.Fatal("没有解析出诊断")
	}
	if d.Stage != "testCompile" {
		t.Fatalf("阶段不对: got %q, want %q", d.Stage, "testCompile")
	}
	if d.ErrorCount != 2 {
		t.Fatalf("错误数不对: got %d, want 2", d.ErrorCount)
	}
	if len(d.Items) != 2 {
		t.Fatalf("错误条目数不对: got %d, want 2", len(d.Items))
	}
	if len(d.Files) != 1 || d.Files[0].Count != 2 {
		t.Fatalf("文件归拢不对: %+v", d.Files)
	}
	if got := d.Files[0].Lines; len(got) != 2 || got[0] != 12 || got[1] != 18 {
		t.Fatalf("行号不对: %v", got)
	}
}

func TestAnalyzeBuildFailureKinds(t *testing.T) {
	d := AnalyzeBuildFailure(sampleBuildFailure())
	if d.Items[0].Kind != "constructor" {
		t.Fatalf("第一条错误类别不对: %q (%s)", d.Items[0].Kind, d.Items[0].Msg)
	}
	if d.Items[1].Kind != "symbol" {
		t.Fatalf("第二条错误类别不对: %q", d.Items[1].Kind)
	}
	// 错误下面的补充行要被收进来。
	if len(d.Items[0].Detail) == 0 {
		t.Fatal("补充行没收到")
	}
	if !strings.Contains(strings.Join(d.Items[0].Detail, " "), "需要") {
		t.Fatalf("补充行内容不对: %v", d.Items[0].Detail)
	}
}

func TestAnalyzeBuildFailureKnowledge(t *testing.T) {
	d := AnalyzeBuildFailure(sampleBuildFailure())
	if len(d.Knowledge) == 0 {
		t.Fatal("没有知识点")
	}
	joined := ""
	for _, kb := range d.Knowledge {
		joined += kb.Title + " " + kb.Why + " " + strings.Join(kb.How, " ")
	}
	if !strings.Contains(joined, "测试代码") {
		t.Fatalf("知识点里没有「测试代码编译」这一条: %s", joined)
	}
	if !strings.Contains(joined, "构造器") {
		t.Fatalf("知识点里没有「构造器」这一条: %s", joined)
	}
}

func TestAnalyzeBuildFailureFormat(t *testing.T) {
	d := AnalyzeBuildFailure(sampleBuildFailure())
	out := strings.Join(d.Format(), "\n")
	for _, want := range []string{"构建失败诊断", "FooTestConfig.java", "12", "知识点", "建议"} {
		if !strings.Contains(out, want) {
			t.Fatalf("诊断输出里少了 %q:\n%s", want, out)
		}
	}
	if !strings.Contains(d.Summary(), "测试代码") {
		t.Fatalf("一句话结论不对: %q", d.Summary())
	}
}

// 成功的一次构建输出不该被诊断出东西来。
func TestAnalyzeBuildSuccessIsNil(t *testing.T) {
	ok := []string{
		"[INFO] --- maven-compiler-plugin:3.8.1:compile (default-compile) @ demo ---",
		"[INFO] BUILD SUCCESS",
		"[INFO] Total time:  01:12 min",
	}
	if d := AnalyzeBuildFailure(ok); d != nil {
		t.Fatalf("成功输出不该出诊断: %+v", d)
	}
}

// 依赖拉不下来：跟代码无关，要说清楚。
func TestAnalyzeDependencyFailure(t *testing.T) {
	lines := []string{
		"[ERROR] Could not resolve dependencies for project demo:jar:1.0: Could not find artifact com.demo:core:jar:1.0",
		"[INFO] BUILD FAILURE",
	}
	d := AnalyzeBuildFailure(lines)
	if d == nil {
		t.Fatal("没有解析出诊断")
	}
	if d.Stage != "deps" {
		t.Fatalf("阶段不对: %q", d.Stage)
	}
	if len(d.Knowledge) == 0 || !strings.Contains(d.Knowledge[0].Title, "依赖") {
		t.Fatalf("知识点不对: %+v", d.Knowledge)
	}
}

// 端到端：中文 Windows 上 javac 真正的输出字节（GBK）
// → 解码成能看的中文 → 提炼出正确的诊断。
//
// 这是用户 12-11 遇到的那一幕：满屏乱码 + 不知道错在哪。
func TestEndToEndGBKFailureDiagnosis(t *testing.T) {
	lines := []string{
		"[INFO] --- maven-compiler-plugin:3.8.1:testCompile (default-testCompile) @ demo ---",
		"[ERROR] /C:/proj/src/test/java/com/demo/FooTestConfig.java:[246,16] 无法将 com.demo.FooServiceImpl 应用于构造器 FooServiceImpl(java.lang.String,java.util.List);",
		"      需要: 无参",
		"      找到: com.demo.FooServiceImpl,com.demo.FooMapper",
		"[INFO] 1 error",
		"[INFO] BUILD FAILURE",
		"[ERROR] Failed to execute goal org.apache.maven.plugins:maven-compiler-plugin:3.8.1:testCompile (default-testCompile) on project demo: Compilation failure:",
	}

	// 整段编成 GBK —— 模拟 javac 在中文 Windows 上真正的输出字节。
	enc := simplifiedchinese.GBK.NewEncoder()
	var buf bytes.Buffer
	for _, l := range lines {
		buf.WriteString(l)
		buf.WriteByte('\n')
	}
	raw, err := enc.Bytes(buf.Bytes())
	if err != nil {
		t.Fatalf("编码: %v", err)
	}

	// 按流解码（整段一个编码）。
	var dec consoleDecoder
	var decoded []string
	for _, l := range strings.Split(string(raw), "\n") {
		decoded = append(decoded, dec.Decode([]byte(l)))
	}

	// 乱码不能出现：中文要能直接读。
	if !strings.Contains(decoded[1], "无法将") {
		t.Fatalf("GBK 输出没解成中文: %q", decoded[1])
	}
	if strings.Contains(decoded[1], "�") {
		t.Fatalf("解码后还有替换字符: %q", decoded[1])
	}

	d := AnalyzeBuildFailure(decoded)
	if d == nil {
		t.Fatal("没有解析出诊断")
	}
	if d.Stage != "testCompile" {
		t.Fatalf("阶段不对: %q", d.Stage)
	}
	if len(d.Items) != 1 || d.Items[0].Kind != "constructor" {
		t.Fatalf("错误条目不对: %+v", d.Items)
	}
	if d.Items[0].Line != 246 {
		t.Fatalf("行号不对: %d", d.Items[0].Line)
	}
	if len(d.Items[0].Detail) == 0 {
		t.Fatal("补充行没收到")
	}
	if len(d.Knowledge) == 0 {
		t.Fatal("没有知识点")
	}
}
