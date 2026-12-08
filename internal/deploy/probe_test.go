package deploy

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestJudgeLogStarted 日志里有启动完成关键字时判定为已启动，
// 并且能读出应用自报的启动耗时。
func TestJudgeLogStarted(t *testing.T) {
	one := probeOnceResult{
		logTail: []string{
			"2026-12-03 10:00:00 INFO  ... Starting ApplicationName using Java 17",
			"2026-12-03 10:00:12 INFO  ... Started ApplicationName in 12.345 seconds",
		},
	}
	alive, reason, text, source := judge(one, nil)
	if !alive {
		t.Fatalf("日志确认启动完成时应当判定为已启动，实际 reason=%q", reason)
	}
	if source != "log" {
		t.Fatalf("日志判定的来源应当是 log，实际 %q", source)
	}
	if text == "" {
		t.Fatal("应当读出日志里的启动耗时描述")
	}
	secs := startupSeconds(text)
	if secs < 12.3 || secs > 12.4 {
		t.Fatalf("启动耗时解析错误: %v", secs)
	}
}

// TestJudgeHTTP 健康检查返回 2xx 判定为已启动。
func TestJudgeHTTP(t *testing.T) {
	one := probeOnceResult{http: "200"}
	alive, reason, _, source := judge(one, nil)
	if !alive {
		t.Fatalf("健康检查 200 应当判定为已启动，实际 reason=%q", reason)
	}
	if source != "http" {
		t.Fatalf("健康检查判定的来源应当是 http，实际 %q", source)
	}
	if !strings.Contains(reason, "200") {
		t.Fatalf("判定依据里应当带上状态码: %q", reason)
	}
}

// TestJudgePortListening 端口开始监听即判定为已启动 —— 这就是「等这个 jar 的端口」。
func TestJudgePortListening(t *testing.T) {
	one := probeOnceResult{
		pid:   4242,
		ports: []portState{{Port: 8080, Listening: true, HTTP: "200"}},
	}
	alive, reason, _, source := judge(one, nil)
	if !alive {
		t.Fatalf("端口在监听时应当判定为已启动，实际 reason=%q", reason)
	}
	if source != "port" {
		t.Fatalf("端口判定的来源应当是 port，实际 %q", source)
	}
	if !strings.Contains(reason, "8080") {
		t.Fatalf("判定依据里应当带上端口号: %q", reason)
	}
}

// TestJudgeProcessAloneIsNotReady 进程在、端口没监听 —— **不能**判定为就绪。
//
// 这是这次重写的核心：nohup 一执行进程就有了，但 Spring 上下文还没起来，
// 端口还没监听。按进程判定等于没探。
func TestJudgeProcessAloneIsNotReady(t *testing.T) {
	one := probeOnceResult{
		pid:   4242,
		ports: []portState{{Port: 8080, Listening: false, HTTP: "-"}},
	}
	alive, reason, _, source := judge(one, nil)
	if alive {
		t.Fatal("进程存在但端口没监听时不应判定为已启动")
	}
	if source != "" {
		t.Fatalf("没就绪时不应有判定来源，实际 %q", source)
	}
	if !strings.Contains(reason, "8080") {
		t.Fatalf("未就绪的原因里应当说清楚还在等哪个端口: %q", reason)
	}
	if !strings.Contains(reason, "4242") {
		t.Fatalf("未就绪的原因里应当带上进程号: %q", reason)
	}
}

// TestJudgeNoCurlFallback 远端没有 curl 时（NOCURL）且没有端口，不应误判为已启动。
func TestJudgeNoCurlFallback(t *testing.T) {
	one := probeOnceResult{http: "NOCURL"}
	alive, _, _, _ := judge(one, nil)
	if alive {
		t.Fatal("没有 curl 且没有端口时不应判定为已启动")
	}
}

// TestJudgeNotAlive 什么都没抓到时判定为未启动。
func TestJudgeNotAlive(t *testing.T) {
	alive, reason, _, _ := judge(probeOnceResult{}, nil)
	if alive {
		t.Fatal("什么都没有时不应判定为已启动")
	}
	if reason == "" {
		t.Fatal("未启动时也要给出判定依据")
	}
	if reason != "应用进程尚未出现" {
		t.Fatalf("进程都没出现时的提示不对: %q", reason)
	}
}

// TestParseProbeOutput 解析一次探活命令的输出。
func TestParseProbeOutput(t *testing.T) {
	out := "__PID__\n" +
		"4242\n" +
		"__LOGS__\n" +
		"__DT_FILE__ /opt/demo/logs/app.log\n" +
		"__DT_BODY__\n" +
		"line1\n" +
		"line2\n" +
		"__DT_FILE__ /opt/demo/logs/bak/old.log\n" +
		"__DT_BODY__\n" +
		"line3\n" +
		"__PORTS__\n" +
		"8080:1:200\n" +
		"8443:0:-\n" +
		"__HTTP__\n" +
		"200\n"
	r := parseProbeOutput(out)
	if r.pid != 4242 {
		t.Fatalf("进程号解析错误: %d", r.pid)
	}
	if len(r.ports) != 2 {
		t.Fatalf("端口段应当解析出 2 个，实际 %d", len(r.ports))
	}
	if r.ports[0].Port != 8080 || !r.ports[0].Listening || r.ports[0].HTTP != "200" {
		t.Fatalf("第一个端口解析错误: %+v", r.ports[0])
	}
	if r.ports[1].Port != 8443 || r.ports[1].Listening {
		t.Fatalf("第二个端口解析错误: %+v", r.ports[1])
	}
	if r.http != "200" {
		t.Fatalf("健康检查段解析错误: %q", r.http)
	}
	if len(r.logs) != 2 {
		t.Fatalf("日志段应当解析出 2 个文件，实际 %d", len(r.logs))
	}
	if r.logs[0].File != "/opt/demo/logs/app.log" {
		t.Fatalf("第一个日志文件解析错误: %q", r.logs[0].File)
	}
	if len(r.logs[0].Lines) != 2 || r.logs[0].Lines[0] != "line1" {
		t.Fatalf("第一个日志文件内容解析错误: %+v", r.logs[0].Lines)
	}
	if r.logs[1].File != "/opt/demo/logs/bak/old.log" {
		t.Fatalf("第二个日志文件解析错误: %q", r.logs[1].File)
	}
	if len(r.logs[1].Lines) != 1 || r.logs[1].Lines[0] != "line3" {
		t.Fatalf("第二个日志文件内容解析错误: %+v", r.logs[1].Lines)
	}
	if r.logFile != "/opt/demo/logs/app.log" {
		t.Fatalf("日志文件段解析错误: %q", r.logFile)
	}
	if len(r.logTail) != 3 {
		t.Fatalf("日志尾部应当是 3 行，实际 %d", len(r.logTail))
	}
	if r.listeningPort() != 8080 {
		t.Fatalf("在监听的端口应当是 8080，实际 %d", r.listeningPort())
	}
}

// TestParseLogPort 从日志里解析应用自报的端口。
func TestParseLogPort(t *testing.T) {
	cases := []struct {
		name string
		line string
		want int
	}{
		{"tomcat", "2026-12-03 10:00:12.331 INFO  [main] o.s.b.w.e.t.TomcatWebServer  : Tomcat started on port(s): 8080 (http) with context path ''", 8080},
		{"tomcat https", "Tomcat started on port(s): 8080 (http) and 8443 (https)", 8080},
		{"netty", "2026-12-03 10:00:12 INFO  [main] c.n.netty.Netty  : Netty started on port(s): 9000", 9000},
		{"undertow", "Undertow started on port(s) 8181", 8181},
		{"none", "2026-12-03 10:00:12 INFO  [main] o.s.b.SpringApplication  : Started App in 3.2 seconds", 0},
	}
	for _, c := range cases {
		got := parseLogPort([]string{c.line})
		if got != c.want {
			t.Fatalf("%s: 端口解析错误，期望 %d 实际 %d（行=%q）", c.name, c.want, got, c.line)
		}
	}
}

// TestFindFailureHint 能从日志里认出启动失败。
func TestFindFailureHint(t *testing.T) {
	lines := []string{
		"2026-12-03 10:00:00 INFO  ... some normal log",
		"2026-12-03 10:00:01 ERROR ... APPLICATION FAILED TO START",
	}
	hit := findFailureHint(lines)
	if hit == "" {
		t.Fatal("应当认出启动失败的特征")
	}
	if !strings.Contains(hit, "APPLICATION FAILED TO START") {
		t.Fatalf("失败特征应当原样返回: %q", hit)
	}
	if findFailureHint([]string{"一切正常"}) != "" {
		t.Fatal("正常日志不应报失败")
	}
}

// TestProbeCommand 检查生成的 shell 命令包含必要的部分。
func TestProbeCommand(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/opt/demo/app-a",
		JarName: "industry-0.0.1-SNAPSHOT.jar",
		URL:     "http://127.0.0.1:8080/actuator/health",
	})
	for _, want := range []string{
		"cd '/opt/demo/app-a'",
		"__PID__",
		"__PORTS__",
		"__HTTP__",
		"__LOGS__",
		"__DT_FILE__",
		"__DT_BODY__",
		"industry-0.0.1-SNAPSHOT.jar",
		"curl",
		"actuator/health",
		// 端口探测必须真的在命令里
		"ss -lnt",
		"netstat -lnt",
		"/proc/[0-9]*",
		// 日志候选必须覆盖子目录（用户的日志在 <部署目录>/logs/ 里）
		"*/*.log",
		"*/*/*.log",
		"*.out",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("探活命令缺少 %q：\n%s", want, cmd)
		}
	}
}

// TestProbeCommandNoURL 没配健康检查时不该去请求那个地址。
//
// 注意：命令里仍然会有 curl —— 它是给每个候选端口做响应探测用的，
// 跟「健康检查 URL」是两回事。
func TestProbeCommandNoURL(t *testing.T) {
	cmd := probeCommand(ProbeOptions{Dir: "/opt/demo/app-a", JarName: "a.jar"})
	if strings.Contains(cmd, "actuator/health") {
		t.Fatalf("没配健康检查 URL 时不该出现那个地址：\n%s", cmd)
	}
	if !strings.Contains(cmd, "echo '__HTTP__'\necho -") {
		t.Fatalf("没配健康检查时健康检查段应当留空：\n%s", cmd)
	}
	// 但端口探测依然要在
	if !strings.Contains(cmd, "ss -lnt") {
		t.Fatalf("没配健康检查 URL 时也必须探测端口：\n%s", cmd)
	}
}

// TestProbeCommandLogFileAbsolute 配了绝对路径的日志文件时，它也要进候选列表。
func TestProbeCommandLogFileAbsolute(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/opt/demo/app-a",
		JarName: "a.jar",
		LogFile: "/var/log/app/startup.log",
	})
	if !strings.Contains(cmd, "/var/log/app/startup.log") {
		t.Fatalf("应当使用指定的日志文件：\n%s", cmd)
	}
	// 自动扫描的候选一个都不能少 —— 用户的日志在子目录里。
	if !strings.Contains(cmd, "*.log") || !strings.Contains(cmd, "*/*.log") {
		t.Fatalf("自动扫描的候选日志不能因为指定了文件就丢掉：\n%s", cmd)
	}
}

// TestProbeCommandLogFileRelative 相对路径要拼到远端部署目录下。
func TestProbeCommandLogFileRelative(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/opt/demo/app-a",
		JarName: "a.jar",
		LogFile: "nohup.out",
	})
	if !strings.Contains(cmd, "/opt/demo/app-a/nohup.out") {
		t.Fatalf("相对路径应当拼到远端目录下：\n%s", cmd)
	}
}

// TestProbeCommandUserPort 用户填了服务端口时要用它。
func TestProbeCommandUserPort(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/opt/demo/app-a",
		JarName: "a.jar",
		Port:    8099,
	})
	if !strings.Contains(cmd, "_cands=\"8099\"") {
		t.Fatalf("用户填的端口应当进入候选端口列表：\n%s", cmd)
	}
}

// TestParseProbeOutputRealScript 这段输出是**在 Git Bash 里真跑探活脚本**得到的
// （模拟远端：部署目录下有 logs/app.log、logs/new.log、logs/quiet.log、logs/bak/ 归档）。
//
// 固化成测试，防止以后改脚本格式时把「只贴本次新增内容」这个特性改坏。
func TestParseProbeOutputRealScript(t *testing.T) {
	out := `__PID__

__LOGS__
__DT_FILE__ /opt/demo/app/logs/app.log
__DT_BODY__
2026-12-03 10:10:00 ERROR [main] o.s.b.SpringApplication  : APPLICATION FAILED TO START
Caused by: java.lang.IllegalStateException: bean init failed
__DT_FILE__ /opt/demo/app/logs/new.log
__DT_BODY__
2026-12-03 10:00:07 ERROR ... brand new file content
__PORTS__
9500:0:000
__HTTP__
-
`
	r := parseProbeOutput(out)
	if len(r.logs) != 2 {
		t.Fatalf("应当解析出 2 个日志文件，实际 %d", len(r.logs))
	}
	if r.logs[0].File != "/opt/demo/app/logs/app.log" {
		t.Fatalf("第一个日志文件不对: %q", r.logs[0].File)
	}
	if len(r.logs[0].Lines) != 2 {
		t.Fatalf("第一个日志文件应当是 2 行，实际 %d", len(r.logs[0].Lines))
	}
	// 失败特征必须能在新内容里认出来 —— 这是展示失败日志的价值所在。
	if hit := findFailureHint(r.logTail); !strings.Contains(hit, "APPLICATION FAILED TO START") {
		t.Fatalf("应当认出启动失败特征，实际 %q", hit)
	}
	// 日志里自报的端口（Tomcat started on port 9500）已经被 shell 提取成候选端口了。
	if r.listeningPort() != 0 {
		t.Fatalf("端口没在监听时不该有就绪端口，实际 %d", r.listeningPort())
	}
	if len(r.ports) != 1 || r.ports[0].Port != 9500 {
		t.Fatalf("候选端口解析错误: %+v", r.ports)
	}
}

// TestProbeCommandLogOffset 日志快照要写进命令，
// 这样只读本次启动新写出来的内容，不会被上一轮的旧日志骗了。
func TestProbeCommandLogOffset(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/opt/demo/app-a",
		JarName: "a.jar",
		LogSnap: LogSnapshot{
			Files:     map[string]int64{"/opt/demo/app-a/logs/app.log": 4096},
			StartUnix: 1765000000,
		},
	})
	if !strings.Contains(cmd, "/opt/demo/app-a/logs/app.log|4096") {
		t.Fatalf("日志快照（路径|大小）应当写进命令：\n%s", cmd)
	}
	if !strings.Contains(cmd, "1765000000") {
		t.Fatalf("快照时刻应当写进命令：\n%s", cmd)
	}
	// 没快照时也不能把变量写坏。
	cmd2 := probeCommand(ProbeOptions{Dir: "/opt/demo/app-a", JarName: "a.jar"})
	if !strings.Contains(cmd2, "_snap=''") {
		t.Fatalf("没有快照时快照变量应当是空串：\n%s", cmd2)
	}
}

// TestProbeCommandLogOffsetLookup 快照的查找方式必须是"整行前缀匹配"，
// 否则 /home/app/log 和 /home/app/log2 这种会互相串。
//
// 新版把「快照 + 所有候选文件大小」合并成**一次** awk 处理，
// 所以查找是在 awk 的数组里做的 —— 但匹配规则同样必须是整行前缀。
func TestProbeCommandLogOffsetLookup(t *testing.T) {
	cmd := probeCommand(ProbeOptions{Dir: "/opt/demo/app-a", JarName: "a.jar"})
	for _, want := range []string{
		`snap[substr($0, 1, i - 1)] = substr($0, i + 1)`,
		`if (path in snap)`,
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("快照查找应当按整行前缀匹配（%q）：\n%s", want, cmd)
		}
	}
}

// TestProbeCommandLowFork 探活脚本每个候选日志文件只该 fork 一次（wc），
// 其余（awk 合并、stat 判断、tail 取内容）都是全局的。
//
// 之前是每个文件一次 wc + 一次 awk + 四次 tail，
// 远端日志目录几十个文件就是几百次 fork —— 一轮探活要一秒多。
func TestProbeCommandLowFork(t *testing.T) {
	cmd := probeCommand(ProbeOptions{Dir: "/opt/demo/app-a", JarName: "a.jar"})
	// 一次 wc 拿全部文件大小。
	if !strings.Contains(cmd, `wc -c "$@"`) {
		t.Fatalf("应当一次 wc 拿全部文件大小：\n%s", cmd)
	}
	// 只出现一次 awk（合并快照与大小的那次）。
	if n := strings.Count(cmd, "snap[substr($0, 1, i - 1)]"); n != 1 {
		t.Fatalf("日志段应当只用一次 awk 处理快照，实际 %d 次：\n%s", n, cmd)
	}
	// 读文件内容的管道固定三段，别越加越多。
	if n := strings.Count(cmd, "tail -c"); n != 3 {
		t.Fatalf("tail -c 应当是 3 次（内容起点 + 字节上限 + 端口提取起点），实际 %d：\n%s", n, cmd)
	}
	if n := strings.Count(cmd, "tail -n"); n != 1 {
		t.Fatalf("tail -n 应当是 1 次（行数上限），实际 %d：\n%s", n, cmd)
	}
}

// TestProbeCommandReadComm 找进程时用 shell 内建 read 读 /proc/<pid>/comm，
// 而不是每个进程 fork 一次 cat —— 远端几百个进程就是几百次 fork。
func TestProbeCommandReadComm(t *testing.T) {
	cmd := probeCommand(ProbeOptions{Dir: "/opt/demo/app-a", JarName: "a.jar"})
	if !strings.Contains(cmd, `read -r _c < "$_d/comm"`) {
		t.Fatalf("应当用内建 read 读 comm：\n%s", cmd)
	}
	if strings.Contains(cmd, `cat "$_d/comm"`) {
		t.Fatalf("不该再为每个进程 fork 一次 cat：\n%s", cmd)
	}
	// /proc 不可用时 glob 会原样展开，要先判一下再重定向。
	if !strings.Contains(cmd, `[ -r "$_d/comm" ] || continue`) {
		t.Fatalf("读 comm 之前应当先判可读：\n%s", cmd)
	}
}

// TestListeningPortPrefersResponsive 一个进程可能同时监听好几个端口
// （业务端口 + 管理端口 + 随机端口），要挑**真的回过 HTTP** 的那个。
func TestListeningPortPrefersResponsive(t *testing.T) {
	one := probeOnceResult{
		ports: []portState{
			{Port: 40403, Listening: true, HTTP: "-"},
			{Port: 9500, Listening: true, HTTP: "200"},
			{Port: 9090, Listening: true, HTTP: "000"},
		},
	}
	if got := one.listeningPort(); got != 9500 {
		t.Fatalf("应当挑能响应 HTTP 的端口 9500，实际 %d", got)
	}
}

// TestListeningPortFallsBackToFirstListening 全都不回 HTTP 时，
// 照样算就绪（socket 已经 LISTEN），挑第一个在监听的。
func TestListeningPortFallsBackToFirstListening(t *testing.T) {
	one := probeOnceResult{
		ports: []portState{
			{Port: 40403, Listening: true, HTTP: "-"},
			{Port: 9500, Listening: true, HTTP: "000"},
		},
	}
	if got := one.listeningPort(); got != 40403 {
		t.Fatalf("应当退回第一个在监听的端口 40403，实际 %d", got)
	}
	alive, _, _, source := judge(one, nil)
	if !alive {
		t.Fatal("端口在监听就算就绪，不该要求 HTTP 必须有响应")
	}
	if source != "port" {
		t.Fatalf("判定来源应当是 port，实际 %q", source)
	}
}

// TestProbeCommandMatchesByCwd 同一台机器上多个应用用**同一个 jar 名**时
// （用户库里 id32 / id34 就是这样），光按 jar 名找进程会认错人。
// 所以要优先按「进程工作目录 = 远端部署目录」精确匹配。
func TestProbeCommandMatchesByCwd(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/opt/demo/demo-project",
		JarName: "industry-0.0.1-SNAPSHOT.jar",
	})
	for _, want := range []string{
		`readlink "$_d/cwd"`,
		`[ "$_cwd" = "$_dir" ]`,
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("探活命令缺少 %q：\n%s", want, cmd)
		}
	}
}

// TestShowProbeLogs 探活失败时，部署日志区里要按文件贴出**本次新增**的日志。
//
// 这段逻辑 UI 测不到（UIA 里没有远端服务器），只能靠单测盯着。
func TestShowProbeLogs(t *testing.T) {
	var lines []string
	lg := func(level, text string) { lines = append(lines, level+" "+text) }
	pr := ProbeResult{
		Logs: []ProbeLogFile{
			{File: "/opt/demo/app/logs/app.log", Lines: []string{"line1", "APPLICATION FAILED TO START"}},
			{File: "/opt/demo/app/logs/new.log", Lines: []string{"new1"}},
		},
	}
	showProbeLogs(lg, pr, "/opt/demo/app")
	joined := strings.Join(lines, "\n")

	// 文件名显示成相对部署目录的路径，用户看着短。
	for _, want := range []string{"logs/app.log", "logs/new.log"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("输出里应当带上日志文件 %q：\n%s", want, joined)
		}
	}
	// 内容要贴出来。
	if !strings.Contains(joined, "APPLICATION FAILED TO START") {
		t.Fatalf("日志内容要贴进部署日志区：\n%s", joined)
	}
	// 每个文件的新增行数要说清楚。
	if !strings.Contains(joined, "新增 2 行") || !strings.Contains(joined, "新增 1 行") {
		t.Fatalf("应当说明每个文件新增了多少行：\n%s", joined)
	}
}

// TestShowProbeLogsNoLogs 一个日志都没找到时不能静默，要说明扫了哪儿。
func TestShowProbeLogsNoLogs(t *testing.T) {
	var lines []string
	lg := func(level, text string) { lines = append(lines, level+" "+text) }
	showProbeLogs(lg, ProbeResult{}, "/opt/demo/app")
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "没有在远端找到") {
		t.Fatalf("没有日志时要给说明：\n%s", joined)
	}
	if !strings.Contains(joined, "/opt/demo/app") {
		t.Fatalf("说明里要带上扫过的目录：\n%s", joined)
	}
	// 用户的启动脚本经常把输出扔进 /dev/null —— 得告诉他怎么改。
	if !strings.Contains(joined, "/dev/null") {
		t.Fatalf("要提醒用户启动脚本重定向到 /dev/null 的问题：\n%s", joined)
	}
}

// TestShowProbeLogsTruncate 行数太多时只显示最后一段，并说清楚被截了。
func TestShowProbeLogsTruncate(t *testing.T) {
	var lines []string
	lg := func(level, text string) { lines = append(lines, level+" "+text) }
	all := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		all = append(all, "line"+strconv.Itoa(i))
	}
	pr := ProbeResult{Logs: []ProbeLogFile{{File: "/opt/demo/app/logs/app.log", Lines: all}}}
	showProbeLogs(lg, pr, "/opt/demo/app")
	joined := strings.Join(lines, "\n")

	if !strings.Contains(joined, "只显示最后 80 行") {
		t.Fatalf("截断了要说清楚：\n%s", joined)
	}
	if strings.Contains(joined, "err   line0\n") {
		t.Fatalf("最早的日志不该再显示：\n%s", joined)
	}
	if !strings.Contains(joined, "err   line199") {
		t.Fatalf("最新的日志必须显示：\n%s", joined)
	}
	// 显示的行数就是 80（第一行是文件头，不算日志行）。
	if got := strings.Count(joined, "\nerr   line"); got != 80 {
		t.Fatalf("应当只显示 80 行日志，实际 %d", got)
	}
}

// TestWaitingForHint 没就绪时的提示要说清楚在等什么。
func TestWaitingForHint(t *testing.T) {
	one := probeOnceResult{
		pid:   4242,
		ports: []portState{{Port: 8080, Listening: false}},
		logTail: []string{
			"2026-12-03 10:00:12 INFO  [main] o.s.b.w.e.t.TomcatWebServer  : Tomcat started on port(s): 8080 (http)",
		},
	}
	hint := one.waitingFor()
	if !strings.Contains(hint, "8080") {
		t.Fatalf("等待提示里应当带上端口号: %q", hint)
	}
	if !strings.Contains(hint, "还没开始监听") {
		t.Fatalf("等待提示应当说清楚还没监听: %q", hint)
	}
}

// TestProbeIntervalAt 探活间隔必须前密后疏并封顶。
//
// 这是「时间预算」方案的核心：起得快的应用要能很快被抓到，
// 起得慢的（2 分钟）后面 20 秒一轮照样等得到。
func TestProbeIntervalAt(t *testing.T) {
	if got := probeIntervalAt(0); got != 0 {
		t.Fatalf("第 0 轮不该等待（第一次立刻探），实际 %s", got)
	}
	prev := time.Duration(0)
	for n := 1; n <= 5; n++ {
		d := probeIntervalAt(n)
		if d <= 0 {
			t.Fatalf("第 %d 轮必须等待，实际 %s", n, d)
		}
		if d < prev {
			t.Fatalf("间隔不该越来越短：第 %d 轮 %s < 第 %d 轮 %s", n, d, n-1, prev)
		}
		prev = d
	}
	// 之后一律封顶，不能无限增长。
	if got := probeIntervalAt(50); got != probeMaxInterval {
		t.Fatalf("间隔应当封顶在 %s，实际 %s", probeMaxInterval, got)
	}
	// 第一轮必须很短 —— 否则「起得快的应用不用白等」这个目标就没了。
	if probeIntervalAt(1) > 3*time.Second {
		t.Fatalf("第一轮间隔太长（%s），快的应用会白等", probeIntervalAt(1))
	}
}

// TestDefaultProbeBudget 默认预算必须盖得住 2 分钟启动的项目。
func TestDefaultProbeBudget(t *testing.T) {
	if DefaultProbeBudget < 150*time.Second {
		t.Fatalf("默认预算 %s 盖不住 2 分钟启动的项目", DefaultProbeBudget)
	}
}

// TestProbeBudget 应用配置里的秒数换算成预算，非法值退回默认。
func TestProbeBudget(t *testing.T) {
	if got := probeBudget(0); got != DefaultProbeBudget {
		t.Fatalf("0 应当退回默认预算，实际 %s", got)
	}
	if got := probeBudget(-5); got != DefaultProbeBudget {
		t.Fatalf("负数应当退回默认预算，实际 %s", got)
	}
	if got := probeBudget(99999); got != DefaultProbeBudget {
		t.Fatalf("离谱的值应当退回默认预算，实际 %s", got)
	}
	if got := probeBudget(300); got != 300*time.Second {
		t.Fatalf("300 秒应当原样生效，实际 %s", got)
	}
}

// TestFindFatalHintStrict 致命特征必须比「可疑特征」严。
//
// Caused by: 只是异常堆栈里的一行，被 catch 住打日志的非致命异常也会出现 ——
// 拿它提前判失败会把其实能起来的应用误报成失败。
func TestFindFatalHintStrict(t *testing.T) {
	fatal := []string{
		"2026-12-03 10:00:01 ERROR ... APPLICATION FAILED TO START",
		"Exception in thread \"main\" java.lang.IllegalStateException",
		"Error starting ApplicationContext",
	}
	for _, l := range fatal {
		if findFatalHint([]string{l}) == "" {
			t.Fatalf("应当认作致命失败：%q", l)
		}
		if findFailureHint([]string{l}) == "" {
			t.Fatalf("致命特征也必然是可疑特征：%q", l)
		}
	}
	// 只有 Caused by: —— 可疑但不能断定，必须继续等。
	only := []string{"2026-12-03 10:00:01 WARN ... retry failed\nCaused by: java.net.SocketTimeoutException"}
	if findFailureHint(only) == "" {
		t.Fatal("Caused by: 应当算可疑特征")
	}
	if findFatalHint(only) != "" {
		t.Fatal("只有 Caused by: 时不该判致命失败 —— 会误伤能起来的应用")
	}
	if findFatalHint([]string{"一切正常"}) != "" {
		t.Fatal("正常日志不该报致命失败")
	}
}

// TestParseProbeOutputRan 解析成功的结果必须标记 ran=true。
//
// 探活命令本身失败（SSH 抖动）时 ran=false，调用方据此不把
// 「没拿到输出」当成「应用没起来」。
func TestParseProbeOutputRan(t *testing.T) {
	r := parseProbeOutput("__PID__\n\n__LOGS__\n__PORTS__\n__HTTP__\n-\n")
	if !r.ran {
		t.Fatal("解析成功的结果应当标记 ran=true")
	}
	// 空的 probeOnceResult（命令失败时返回的就是它）必须 ran=false。
	if (probeOnceResult{}).ran {
		t.Fatal("零值必须 ran=false")
	}
}
