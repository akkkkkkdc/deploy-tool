package deploy

import (
	"strings"
	"testing"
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
	alive, reason, text, source := judge(one)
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
	alive, reason, _, source := judge(one)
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
	alive, reason, _, source := judge(one)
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
	alive, reason, _, source := judge(one)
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
	alive, _, _, _ := judge(one)
	if alive {
		t.Fatal("没有 curl 且没有端口时不应判定为已启动")
	}
}

// TestJudgeNotAlive 什么都没抓到时判定为未启动。
func TestJudgeNotAlive(t *testing.T) {
	alive, reason, _, _ := judge(probeOnceResult{})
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
		"__PORTS__\n" +
		"8080:1:200\n" +
		"8443:0:-\n" +
		"__HTTP__\n" +
		"200\n" +
		"__LOGFILE__\n" +
		"/home/wy/app.log\n" +
		"__LOGTAIL__\n" +
		"line1\n" +
		"line2\n"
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
	if r.logFile != "/home/wy/app.log" {
		t.Fatalf("日志文件段解析错误: %q", r.logFile)
	}
	if len(r.logTail) != 2 {
		t.Fatalf("日志尾部应当是 2 行，实际 %d", len(r.logTail))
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
		Dir:     "/home/wy/testA",
		JarName: "industry-0.0.1-SNAPSHOT.jar",
		URL:     "http://127.0.0.1:8080/actuator/health",
	})
	for _, want := range []string{
		"cd '/home/wy/testA'",
		"__PID__",
		"__PORTS__",
		"__HTTP__",
		"__LOGFILE__",
		"__LOGTAIL__",
		"industry-0.0.1-SNAPSHOT.jar",
		"curl",
		"actuator/health",
		// 端口探测必须真的在命令里
		"ss -lnt",
		"netstat -lnt",
		"/proc/[0-9]*",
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
	cmd := probeCommand(ProbeOptions{Dir: "/home/wy/testA", JarName: "a.jar"})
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

// TestProbeCommandLogFileAbsolute 配了绝对路径的日志文件时直接用它。
func TestProbeCommandLogFileAbsolute(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/home/wy/testA",
		JarName: "a.jar",
		LogFile: "/var/log/app/startup.log",
	})
	if !strings.Contains(cmd, "/var/log/app/startup.log") {
		t.Fatalf("应当使用指定的日志文件：\n%s", cmd)
	}
	// 指定了日志文件就直接用它，不再走「自动找最新 .log」那条分支。
	if !strings.Contains(cmd, "_logfile='/var/log/app/startup.log'") {
		t.Fatalf("应当把日志文件直接填进命令：\n%s", cmd)
	}
}

// TestProbeCommandLogFileRelative 相对路径要拼到远端部署目录下。
func TestProbeCommandLogFileRelative(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/home/wy/testA",
		JarName: "a.jar",
		LogFile: "nohup.out",
	})
	if !strings.Contains(cmd, "/home/wy/testA/nohup.out") {
		t.Fatalf("相对路径应当拼到远端目录下：\n%s", cmd)
	}
}

// TestProbeCommandUserPort 用户填了服务端口时要用它。
func TestProbeCommandUserPort(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/home/wy/testA",
		JarName: "a.jar",
		Port:    8099,
	})
	if !strings.Contains(cmd, "_cands=\"8099\"") {
		t.Fatalf("用户填的端口应当进入候选端口列表：\n%s", cmd)
	}
}

// TestProbeCommandLogOffset 日志偏移量要写进命令，
// 这样只读本次启动新写出来的内容，不会被上一轮的旧日志骗了。
func TestProbeCommandLogOffset(t *testing.T) {
	cmd := probeCommand(ProbeOptions{
		Dir:     "/home/wy/testA",
		JarName: "a.jar",
		LogPath: "/home/wy/testA/nohup.out",
		LogSize: 4096,
	})
	if !strings.Contains(cmd, "_off=4096") {
		t.Fatalf("日志偏移量应当写进命令：\n%s", cmd)
	}
	if !strings.Contains(cmd, "/home/wy/testA/nohup.out") {
		t.Fatalf("启动前的日志路径应当写进命令：\n%s", cmd)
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
	alive, _, _, source := judge(one)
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
		Dir:     "/home/wuyuan/server/shuangdi-imaster",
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
