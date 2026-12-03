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

// TestJudgeHTTPFailureFallsBackToProcess 健康检查 500 但进程在，仍算已启动
// （进程兜底），不能因为健康检查没配好就判定失败。
func TestJudgeHTTPFailureFallsBackToProcess(t *testing.T) {
	one := probeOnceResult{http: "500", proc: "root 123 java -jar app.jar"}
	alive, reason, _, source := judge(one)
	if !alive {
		t.Fatalf("进程存在时应当判定为已启动，实际 reason=%q", reason)
	}
	if source != "process" {
		t.Fatalf("健康检查失败后应当退回进程判定，实际来源 %q", source)
	}
}

// TestJudgeNoCurlFallback 远端没有 curl 时（NOCURL）不应误判为已启动。
func TestJudgeNoCurlFallback(t *testing.T) {
	one := probeOnceResult{http: "NOCURL"}
	alive, _, _, _ := judge(one)
	if alive {
		t.Fatal("没有 curl 且没有进程时不应判定为已启动")
	}
}

// TestJudgeProcess 进程存在即判定为已启动（零配置兜底）。
func TestJudgeProcess(t *testing.T) {
	one := probeOnceResult{proc: "root 123 java -jar industry-0.0.1-SNAPSHOT.jar"}
	alive, reason, _, source := judge(one)
	if !alive {
		t.Fatalf("进程存在时应当判定为已启动，实际 reason=%q", reason)
	}
	if source != "process" {
		t.Fatalf("进程判定的来源应当是 process，实际 %q", source)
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
}

// TestParseProbeOutput 解析一次探活命令的输出。
func TestParseProbeOutput(t *testing.T) {
	out := "__PROC__\n" +
		"root 123 java -jar app.jar\n" +
		"__HTTP__\n" +
		"200\n" +
		"__LOGFILE__\n" +
		"/home/wy/app.log\n" +
		"__LOGTAIL__\n" +
		"line1\n" +
		"line2\n"
	r := parseProbeOutput(out)
	if !strings.Contains(r.proc, "java -jar app.jar") {
		t.Fatalf("进程段解析错误: %q", r.proc)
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
		"__PROC__",
		"__HTTP__",
		"__LOGFILE__",
		"__LOGTAIL__",
		"industry-0.0.1-SNAPSHOT.jar",
		"curl",
		"actuator/health",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("探活命令缺少 %q：\n%s", want, cmd)
		}
	}
}

// TestProbeCommandNoURL 没配健康检查时不应出现 curl。
func TestProbeCommandNoURL(t *testing.T) {
	cmd := probeCommand(ProbeOptions{Dir: "/home/wy/testA", JarName: "a.jar"})
	if strings.Contains(cmd, "curl") {
		t.Fatalf("没配健康检查 URL 时不应出现 curl：\n%s", cmd)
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
	if strings.Contains(cmd, "ls -1t") {
		t.Fatalf("指定了日志文件就不该再自动查找：\n%s", cmd)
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
