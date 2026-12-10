package deploy

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestValidateRemoteRelPath 路径注入必须被挡住。
//
// relPath 会拼进远端地址（虽然现在全走 SFTP，不拼 shell，
// 但路径穿越依然要挡 —— 不能读到部署目录外面的东西）。
func TestValidateRemoteRelPath(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"/etc/passwd",
		"../secrets.log",
		"logs/../../etc/passwd",
		"logs/..",
		"..",
		"logs\\windows.log",
		"logs/it's.log",
		"logs/a\"b.log",
		"logs/`id`.log",
		"logs/$(id).log",
		"logs/a;b.log",
		"logs/a|b.log",
		"logs/a&b.log",
		"logs/a<b.log",
		"logs/a>b.log",
		"logs/a(b).log",
		"logs/a\nb.log",
		"logs/a\tb.log",
		"logs/*.log",
		"logs/a?.log",
		"logs/a[b].log",
		"logs/{a,b}.log",
		"logs/a!b.log",
		"logs//a.log",
		"logs/./a.log",
	}
	for _, p := range bad {
		if err := ValidateRemoteRelPath(p); err == nil {
			t.Errorf("路径 %q 应该被拒绝，却通过了", p)
		}
	}

	good := []string{
		"industry-error.log",
		"logs/industry-error.log",
		"logs/industry-success.log",
		"logs/bak/industry-error.log.2024",
		"logs/industry-debug.log",
	}
	for _, p := range good {
		if err := ValidateRemoteRelPath(p); err != nil {
			t.Errorf("路径 %q 应该放行，却被拒了：%v", p, err)
		}
	}
}

// TestLogKind 从文件名认出错误日志 / 成功日志。
func TestLogKind(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"industry-error.log", "error"},
		{"industry-ERROR.log", "error"},
		{"app-failure.log", "error"},
		{"exception-2024.log", "error"},
		{"industry-success.log", "success"},
		{"industry-debug.log", "debug"},
		{"industry.log", "log"},
		{"application.log", "log"},
	}
	for _, c := range cases {
		if got := logKind(c.name); got != c.want {
			t.Errorf("logKind(%q) = %q，期望 %q", c.name, got, c.want)
		}
	}
}

// TestIsLogFile 只认日志文件。
func TestIsLogFile(t *testing.T) {
	for _, n := range []string{"a.log", "A.LOG", "industry-error.log", "x.log.1"} {
		if !isLogFile(n) {
			t.Errorf("%q 应该算日志文件", n)
		}
	}
	for _, n := range []string{"deploy.txt", "application-uat.yaml", "industry.jar", "demo-start.sh"} {
		if isLogFile(n) {
			t.Errorf("%q 不该算日志文件", n)
		}
	}
}

// TestDecodeRemoteText UTF-8 与 GBK 都要能读。
func TestDecodeRemoteText(t *testing.T) {
	// UTF-8
	utf8Text := "启动成功\n端口 8080 已监听\n"
	text, enc, lines := decodeRemoteText([]byte(utf8Text), false)
	if enc != "utf-8" {
		t.Fatalf("编码判断不对：%q", enc)
	}
	if text != utf8Text {
		t.Fatalf("内容不对：%q", text)
	}
	if lines != 2 {
		t.Fatalf("行数不对：%d", lines)
	}

	// GBK：「中文日志」在 GBK 下是 8 个字节
	// 中=D6D0 文=CEC4 日=C8D5 志=D6BE
	gbkBytes := []byte{0xd6, 0xd0, 0xce, 0xc4, 0xc8, 0xd5, 0xd6, 0xbe}
	if utf8.Valid(gbkBytes) {
		t.Fatalf("这段字节不该是合法 UTF-8")
	}
	text, enc, _ = decodeRemoteText(gbkBytes, false)
	if enc != "gbk" {
		t.Fatalf("编码判断不对：%q（%q）", enc, text)
	}
	if text != "中文日志" {
		t.Fatalf("GBK 解码结果不对：%q", text)
	}
}

// TestDecodeRemoteTextGBKWithASCII GBK 日志里混着 ASCII 时不能被误裁。
//
// 「abc中」在 GBK 下是 61 62 63 D6 D0。D0 单独拎出来也像个 UTF-8 起始字节，
// 光看「裁掉后能不能合法解码」的话，这行会被裁成 "abc" 还被标成 utf-8。
func TestDecodeRemoteTextGBKWithASCII(t *testing.T) {
	data := []byte{0x61, 0x62, 0x63, 0xd6, 0xd0} // abc中
	text, enc, _ := decodeRemoteText(data, false)
	if enc != "gbk" {
		t.Fatalf("应该判成 gbk，却判成 %q（%q）", enc, text)
	}
	if text != "abc中" {
		t.Fatalf("GBK 解码结果不对：%q", text)
	}
}

// TestDecodeRemoteTextPartialUTF8 截断时尾部可能留着半个中文字。
//
// 这时候内容本身是合法 UTF-8，只是最后那个字符被切了 ——
// 必须当 UTF-8 处理，不能因为「非法 UTF-8」就整个按 GBK 解成乱码。
func TestDecodeRemoteTextPartialUTF8(t *testing.T) {
	// 首行是半个字（被切掉），尾行也停在半个字上
	// 「这」= E8 BF 99，末尾只剩 E8 BF
	data := []byte("\xe4\xb8\n中间完整\n结尾被切\xe8\xbf")
	text, enc, _ := decodeRemoteText(data, true)
	if enc != "utf-8" {
		t.Fatalf("截断的 UTF-8 应该判成 utf-8，却判成 %q", enc)
	}
	if !strings.Contains(text, "中间完整") || !strings.HasSuffix(text, "结尾被切") {
		t.Fatalf("内容不对：%q", text)
	}
	if strings.ContainsRune(text, utf8.RuneError) {
		t.Fatalf("不该出现替换字符：%q", text)
	}
}

// TestDecodeRemoteTextTruncated 截断时第一行可能被切了半截，要丢掉。
func TestDecodeRemoteTextTruncated(t *testing.T) {
	// 第一行是半个中文字（被切掉），第二行是完整的
	data := []byte("\xe4\xb8\n完整的一行\n")
	text, _, lines := decodeRemoteText(data, true)
	if strings.Contains(text, "完整") && strings.Count(text, "\n") > 1 {
		t.Fatalf("截断后应该只留第二行：%q", text)
	}
	if lines != 1 {
		t.Fatalf("行数不对：%d（%q）", lines, text)
	}
}

// TestSortRemoteLogs 新的在前；时间一样按名字排，顺序稳定。
func TestSortRemoteLogs(t *testing.T) {
	files := []RemoteLogFile{
		{Path: "logs/b.log", Name: "b.log", ModUnix: 100},
		{Path: "logs/a.log", Name: "a.log", ModUnix: 100},
		{Path: "logs/new.log", Name: "new.log", ModUnix: 200},
	}
	sortRemoteLogs(files)
	if files[0].Path != "logs/new.log" {
		t.Fatalf("最新的应该在最前：%v", files)
	}
	if files[1].Path != "logs/a.log" || files[2].Path != "logs/b.log" {
		t.Fatalf("时间相同要按名字排：%v", files)
	}
}

// TestIsRotatedLog 按日期滚动的历史日志要认出来。
//
// 用户那边的 logs/ 里除了当前正在写的 industry-error.log，
// 还堆着一串 industry-error-2026-12-05.log —— 那是历史，默认不列。
func TestIsRotatedLog(t *testing.T) {
	rotated := []string{
		"industry-error-2026-12-05.log",  // 按天归档（logback 那套）
		"industry-error-20261205.log",    // 同上，日期不带横杠
		"industry-error.log.20241201",    // 归档时改名
		"industry-error.log.2024-12-01",  // 归档时改名，日期带横杠
		"industry-error.2026-12-05.log",  // 点号分隔
		"industry-error-2026-12-05-10.log", // 按小时归档
		"industry-error-2026-12-05.log.gz", // 压缩过的归档
		"industry-error.log.20241201.gz",   // 压缩过的归档（日期在扩展名后面）
	}
	for _, name := range rotated {
		if !isRotatedLog(name) {
			t.Errorf("%q 是按天滚动的历史日志，应该认出来", name)
		}
	}

	current := []string{
		"industry-error.log",
		"industry-success.log",
		"industry-debug.log",
		"app.log",
		"logs.log",
		"error.log",
		"industry-error2.log",  // 结尾是数字，但不是日期
		"app-2026.log",         // 四位年份不算日期
		"app-123456.log",       // 六位数字不算日期
		"app-20261345.log",     // 日期不合法
		"report-20261205-weekly.log", // 日期不在结尾（后面还有别的）
	}
	for _, name := range current {
		if isRotatedLog(name) {
			t.Errorf("%q 是当前日志，不该被当成历史", name)
		}
	}
}

// TestIsArchiveDir 归档目录要认出来。
func TestIsArchiveDir(t *testing.T) {
	for _, name := range []string{"bak", "BAK", "backup", "archive", "archives", "history", "old", "rotate"} {
		if !isArchiveDir(name) {
			t.Errorf("%q 是归档目录，应该认出来", name)
		}
	}
	for _, name := range []string{"logs", "log", "app", "backup2", "bakery"} {
		if isArchiveDir(name) {
			t.Errorf("%q 不是归档目录，不该被认成归档", name)
		}
	}
}

// TestLooksLikeDate 日期判定。
func TestLooksLikeDate(t *testing.T) {
	for _, s := range []string{"2026-12-05", "20261205"} {
		if !looksLikeDate(s) {
			t.Errorf("%q 应该是日期", s)
		}
	}
	for _, s := range []string{"2026-13-05", "2026-12-32", "2026-12", "26-12-05", "", "abc"} {
		if looksLikeDate(s) {
			t.Errorf("%q 不该被当成合法日期", s)
		}
	}
}

// TestTailLinesWithAnchor 只留最后 200 行，但保底要有一个时间点。
func TestTailLinesWithAnchor(t *testing.T) {
	// 不到上限：一行都不动
	w := tailLinesWithAnchor("第一行\n第二行\n第三行\n")
	if w.truncated {
		t.Fatalf("3 行不该被裁")
	}
	if w.lines != 3 || w.text != "第一行\n第二行\n第三行\n" {
		t.Fatalf("不该动内容：lines=%d text=%q", w.lines, w.text)
	}
	if w.anchorTS != "" {
		t.Fatalf("没有时间戳就不该有锚点：%q", w.anchorTS)
	}

	// 超过上限：只留最后 200 行
	var sb strings.Builder
	for i := 1; i <= 500; i++ {
		sb.WriteString(fmt.Sprintf("第 %d 行\n", i))
	}
	w = tailLinesWithAnchor(sb.String())
	if !w.truncated {
		t.Fatalf("500 行应该被裁到 200 行")
	}
	if w.lines != 200 {
		t.Fatalf("应该留 200 行，实际 %d", w.lines)
	}
	if !strings.HasPrefix(w.text, "第 301 行\n") {
		t.Fatalf("应该从第 301 行开始：%q", w.text[:40])
	}
	if !strings.HasSuffix(w.text, "第 500 行\n") {
		t.Fatalf("应该到第 500 行结束：%q", w.text[len(w.text)-40:])
	}
	if strings.Contains(w.text, "第 300 行") {
		t.Fatalf("第 300 行不该留下")
	}
	if got := strings.Count(w.text, "\n"); got != 200 {
		t.Fatalf("换行数应为 200，实际 %d", got)
	}
	if w.anchorTS != "" {
		t.Fatalf("这份日志没有时间戳，不该有锚点：%q", w.anchorTS)
	}
}

// TestTailLinesWithAnchorKeepsTimestamp 尾部 200 行里有时间戳时，行为不变。
func TestTailLinesWithAnchorKeepsTimestamp(t *testing.T) {
	var sb strings.Builder
	for i := 1; i <= 500; i++ {
		sb.WriteString(fmt.Sprintf("2026-12-10 10:%02d:%02d 第 %d 行\n", (i/60)%60, i%60, i))
	}
	w := tailLinesWithAnchor(sb.String())
	if w.lines != 200 {
		t.Fatalf("应该还是只留 200 行，实际 %d", w.lines)
	}
	if w.tailLines != 200 {
		t.Fatalf("尾部窗口应该是 200 行，实际 %d", w.tailLines)
	}
	// 锚点 = 最后一行的时间戳（第 500 行 → 10:08:20）
	if w.anchorTS != "2026-12-10 10:08:20" {
		t.Fatalf("锚点时间不对：%q", w.anchorTS)
	}
	if w.skipped != 0 {
		t.Fatalf("不该折叠：%d", w.skipped)
	}
}

// TestTailLinesWithAnchorExtendsWindow 尾部 200 行没有时间戳时要往回多带。
func TestTailLinesWithAnchorExtendsWindow(t *testing.T) {
	var sb strings.Builder
	for i := 1; i <= 500; i++ {
		if i == 250 {
			sb.WriteString("2026-12-10 10:10:22.476 关键的一行\n")
			continue
		}
		sb.WriteString(fmt.Sprintf("堆栈第 %d 行\n", i))
	}
	w := tailLinesWithAnchor(sb.String())
	if !w.truncated {
		t.Fatalf("应该被裁过")
	}
	// 窗口要扩到第 250 行 —— 251 行
	if w.lines != 251 {
		t.Fatalf("应该扩到 251 行，实际 %d", w.lines)
	}
	if w.tailLines != 251 {
		t.Fatalf("尾部窗口应该是 251 行，实际 %d", w.tailLines)
	}
	if !strings.HasPrefix(w.text, "2026-12-10 10:10:22.476 关键的一行\n") {
		t.Fatalf("第一行应该是那个时间点：%q", w.text[:60])
	}
	if w.anchorTS != "2026-12-10 10:10:22.476" {
		t.Fatalf("锚点时间不对：%q", w.anchorTS)
	}
	if w.skipped != 0 {
		t.Fatalf("不该折叠：%d", w.skipped)
	}
	// 展开之后，界面上按时间跳转仍要认得出这一行（行号 0）
	es := parseLogEntries(w.text)
	if len(es) == 0 || es[0].Line != 0 || es[0].TS != "2026-12-10 10:10:22.476" {
		t.Fatalf("时间点行号不对：%v", es)
	}
}

// TestTailLinesWithAnchorFoldsFarAnchor 时间点离得太远时折叠中间，并保住锚点。
func TestTailLinesWithAnchorFoldsFarAnchor(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("2026-12-10 10:10:22.476 很早以前的一行\n")
	for i := 2; i <= 5000; i++ {
		sb.WriteString(fmt.Sprintf("堆栈第 %d 行\n", i))
	}
	w := tailLinesWithAnchor(sb.String())
	if w.lines != 202 {
		t.Fatalf("应该是 200 行 + 锚点 + 折叠标记 = 202 行，实际 %d", w.lines)
	}
	if w.tailLines != 200 {
		t.Fatalf("尾部窗口应该是 200 行，实际 %d", w.tailLines)
	}
	if w.skipped != 4799 {
		t.Fatalf("折叠行数不对：%d", w.skipped)
	}
	if w.anchorTS != "2026-12-10 10:10:22.476" {
		t.Fatalf("锚点时间不对：%q", w.anchorTS)
	}
	if !strings.HasPrefix(w.text, "2026-12-10 10:10:22.476 很早以前的一行\n") {
		t.Fatalf("第一行应该是锚点：%q", w.text[:60])
	}
	if !strings.Contains(w.text, "中间折叠了 4799 行") {
		t.Fatalf("应该有折叠标记：%q", w.text[:120])
	}
	if !strings.HasSuffix(w.text, "堆栈第 5000 行\n") {
		t.Fatalf("应该到文件末尾：%q", w.text[len(w.text)-40:])
	}
}

// TestTailLinesWithAnchorNoTimestampAnywhere 整份日志都没有时间戳时不硬凑。
func TestTailLinesWithAnchorNoTimestampAnywhere(t *testing.T) {
	var sb strings.Builder
	for i := 1; i <= 500; i++ {
		sb.WriteString(fmt.Sprintf("没有时间戳的第 %d 行\n", i))
	}
	w := tailLinesWithAnchor(sb.String())
	if w.lines != 200 {
		t.Fatalf("应该只留 200 行，实际 %d", w.lines)
	}
	if w.anchorTS != "" {
		t.Fatalf("不该硬凑时间点：%q", w.anchorTS)
	}
	if w.skipped != 0 {
		t.Fatalf("不该折叠：%d", w.skipped)
	}
}

// TestParseLogEntries 时间戳要认出来，界面靠它按时间跳。
func TestParseLogEntries(t *testing.T) {
	text := strings.Join([]string{
		"2026-12-07 10:00:01 ERROR 应用启动失败",
		"java.lang.NullPointerException: 参数为空",
		"\tat com.foo.Bar.run(Bar.java:42)",
		"2026-12-07 10:00:02,123 INFO 重试一次",
		"[2026-12-07T10:00:03.500Z] WARN 又是那种情况",
		"10:00:04 DEBUG 只有时分秒",
	}, "\n")

	es := parseLogEntries(text)
	if len(es) != 4 {
		t.Fatalf("应该认出 4 个时间点，实际 %d：%v", len(es), es)
	}

	if es[0].Line != 0 || es[0].TS != "2026-12-07 10:00:01" {
		t.Errorf("第一个时间点不对：%+v", es[0])
	}
	// 堆栈那几行不是时间戳，不该被算进去
	if es[1].Line != 3 {
		t.Errorf("第二个时间点应在第 3 行，实际 %d", es[1].Line)
	}
	if es[1].TS != "2026-12-07 10:00:02,123" {
		t.Errorf("logback 的逗号毫秒不该被砍掉：%q", es[1].TS)
	}
	if es[2].TS != "2026-12-07T10:00:03.500" {
		t.Errorf("ISO 时间不对：%q", es[2].TS)
	}
	if es[3].TS != "10:00:04" {
		t.Errorf("只有时分秒的应该原样保留：%q", es[3].TS)
	}

	// 毫秒要对
	if es[1].Ms%1000 != 123 {
		t.Errorf("毫秒应为 123，实际 %d", es[1].Ms)
	}
	if es[2].Ms%1000 != 500 {
		t.Errorf("毫秒应为 500，实际 %d", es[2].Ms)
	}

	// 只有时分秒的那条，日期要跟前面带日期的补齐
	y, mo, d := time.UnixMilli(es[3].Ms).Date()
	if y != 2026 || mo != time.December || d != 7 {
		t.Errorf("日期应补成 2026-12-07，实际 %v", time.UnixMilli(es[3].Ms))
	}

	// 时间必须递增
	for i := 1; i < len(es); i++ {
		if es[i].Ms < es[i-1].Ms {
			t.Errorf("时间应该递增：%v", es)
		}
	}
}

// TestParseLogEntriesNoTimestamp 没有时间戳的日志不该硬凑。
func TestParseLogEntriesNoTimestamp(t *testing.T) {
	text := "hello\nworld\nno timestamp here\n"
	if es := parseLogEntries(text); len(es) != 0 {
		t.Fatalf("不该认出时间点：%v", es)
	}
}