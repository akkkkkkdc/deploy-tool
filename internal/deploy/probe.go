package deploy

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"deploytool/internal/sshx"
)

// 探活的默认节奏。
const (
	// DefaultProbeInterval 两次探活之间的等待间隔。
	DefaultProbeInterval = 30 * time.Second
	// DefaultProbeAttempts 最多探活几次。
	DefaultProbeAttempts = 5
	// probeLogLines 失败时抓取多少行远端日志。
	probeLogLines = 60
)

// ProbeOptions 一次探活的配置。
type ProbeOptions struct {
	// Dir 远端部署目录（进程与日志的查找位置）。
	Dir string
	// JarName 用于在远端匹配 java 进程。
	JarName string
	// URL 健康检查地址（可选）。配了就多一路判定，能确认应用真的可用了。
	URL string
	// LogFile 启动日志文件名（可选）。支持绝对路径，或相对 Dir 的相对路径。
	// 配了就能从日志里读出精确的启动耗时与失败原因。
	LogFile string
	// Interval 探活间隔，默认 30 秒。
	Interval time.Duration
	// MaxAttempts 最多探活几次，默认 5 次。
	MaxAttempts int
	// Log 输出探活过程。
	Log Logger
}

// ProbeResult 探活结论。
type ProbeResult struct {
	// Alive 应用是否已经起来。
	Alive bool
	// StartupMs 从开始探活到确认起来用了多久（毫秒）。
	StartupMs int64
	// Attempts 实际探了多少次。
	Attempts int
	// Reason 判定依据（给人看的一句话）。
	Reason string
	// Source 判定来源：log / http / process。
	//
	// 只有 log（应用自己在日志里报告了启动完成）这一层能给出**真实**的启动耗时；
	// http 与 process 只能说明"它已经起来了"，那一刻离真正的启动完成可能还差很远
	// （脚本一返回进程就存在是常事）。
	Source string
	// LogTail 远端日志尾部，失败时打出来给用户看。
	LogTail []string
	// LogStartupText 从日志里读到的启动耗时描述。
	// Spring Boot 会打印 "Started Xxx in 12.345 seconds"，这是最精确的启动耗时。
	LogStartupText string
}

// startedRe 匹配 Spring Boot 的启动完成日志：
// "Started ApplicationName in 12.345 seconds"
var startedRe = regexp.MustCompile(`(?i)Started\s+(\S+)\s+in\s+([\d.]+)\s+seconds`)

// failureHints 启动失败的典型特征。
var failureHints = []string{
	"APPLICATION FAILED TO START",
	"Error starting ApplicationContext",
	"Exception in thread \"main\"",
	"Address already in use",
	"Caused by:",
	"OutOfMemoryError",
	"NoClassDefFoundError",
}

// Probe 等待应用真正启动起来。
//
// 判定按三层，从强到弱：
//
//  1. **日志**里有启动完成关键字（"Started X in 12.3 seconds"）—— 最强，
//     还能顺带给出精确的启动耗时。
//  2. **健康检查 URL** 返回 2xx/3xx —— 确认应用真的能提供服务。
//  3. **进程**存在（远端能匹配到 Jar 名）—— 兜底，零配置就能用。
//
// 节奏：第一次立刻探（应用起得快就不用白等 30 秒），之后每 Interval 一次，
// 最多 MaxAttempts 次。用户可以在应用配置里关掉探活。
func Probe(ctx context.Context, conn *sshx.Conn, opt ProbeOptions) ProbeResult {
	logf := func(level, format string, a ...any) {
		if opt.Log != nil {
			opt.Log(level, fmt.Sprintf(format, a...))
		}
	}
	interval := opt.Interval
	if interval <= 0 {
		interval = DefaultProbeInterval
	}
	maxAttempts := opt.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultProbeAttempts
	}

	started := time.Now()
	var res ProbeResult

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			logf("info", "  应用尚未就绪，%s 后进行第 %d/%d 次探活 …", interval, attempt, maxAttempts)
			select {
			case <-ctx.Done():
				res.Attempts = attempt - 1
				res.Reason = "探活已取消"
				return res
			case <-time.After(interval):
			}
		} else {
			logf("info", "  开始探活（最多 %d 次，间隔 %s）…", maxAttempts, interval)
		}

		one := probeOnce(conn, opt)
		res.Attempts = attempt

		alive, reason, startupText, source := judge(one)
		if alive {
			res.Alive = true
			res.StartupMs = time.Since(started).Milliseconds()
			res.Reason = reason
			res.Source = source
			res.LogStartupText = startupText
			logf("ok", "  探活通过（第 %d/%d 次）：%s", attempt, maxAttempts, reason)
			if secs := startupSeconds(startupText); secs > 0 {
				logf("ok", "  应用自身报告的启动耗时：%.1f 秒", secs)
			} else {
				logf("info", "  说明：本次是按「%s」判定就绪的，不是应用自报的启动耗时", sourceText(source))
			}
			return res
		}

		// 没起来。记下原因，看日志里是不是已经明确启动失败了。
		res.Reason = reason
		if hit := findFailureHint(one.logTail); hit != "" {
			res.Reason = "检测到启动失败：" + hit
			logf("warn", "  第 %d/%d 次探活未通过：%s", attempt, maxAttempts, hit)
		} else {
			logf("info", "  第 %d/%d 次探活未通过：%s", attempt, maxAttempts, reason)
		}
		res.LogTail = one.logTail
	}

	res.StartupMs = time.Since(started).Milliseconds()
	// 5 次都没探到进程，且日志里也没有明确的失败特征 —— 有一种很常见的情况：
	// 启动脚本是**前台**运行的（没用 nohup / &），脚本返回时进程其实已经退出了。
	// 这种情况下探活必然探不到，提示用户关掉探活，而不是让他们对着日志猜。
	if res.Reason == "应用进程尚未出现" {
		res.Reason += "（若启动脚本是前台运行、未使用 nohup/&，可在本应用配置里关闭启动探活）"
	}
	return res
}

// judge 对一次探活的结果做判定。
//
// 返回：是否已启动 / 判定依据 / 日志里的启动耗时描述 / 判定来源。
//
// 判定从强到弱：日志关键字 > 健康检查 > 进程存在。
func judge(one probeOnceResult) (alive bool, reason string, startupText string, source string) {
	// ① 日志里有启动完成关键字 —— 最强，还能顺带给出精确的启动耗时。
	if m := startedRe.FindStringSubmatch(strings.Join(one.logTail, "\n")); m != nil {
		return true, fmt.Sprintf("日志确认启动完成：%s", m[0]), m[0], "log"
	}
	// ② 健康检查 URL 可用。
	if one.http != "" && one.http != "NOCURL" && one.http != "000" {
		if code, err := strconv.Atoi(one.http); err == nil && code >= 200 && code < 400 {
			return true, fmt.Sprintf("健康检查返回 %d", code), "", "http"
		}
	}
	// ③ 进程存在（零配置兜底）。
	if strings.TrimSpace(one.proc) != "" {
		return true, "远端进程已存在", "", "process"
	}
	return false, "应用进程尚未出现", "", ""
}

// sourceText 把判定来源翻译成人话。
func sourceText(source string) string {
	switch source {
	case "log":
		return "日志自报"
	case "http":
		return "健康检查"
	case "process":
		return "进程存在"
	default:
		return "未知方式"
	}
}

// startupSeconds 从「Started X in 12.3 seconds」里解析出秒数。
func startupSeconds(text string) float64 {
	m := startedRe.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	secs, _ := strconv.ParseFloat(m[2], 64)
	return secs
}

// findFailureHint 在日志里找启动失败的特征。
func findFailureHint(lines []string) string {
	for _, l := range lines {
		for _, h := range failureHints {
			if strings.Contains(l, h) {
				return strings.TrimSpace(l)
			}
		}
	}
	return ""
}

// probeOnce 执行一次探活，拿到进程、健康检查与日志三样信息。
type probeOnceResult struct {
	proc    string
	http    string
	logFile string
	logTail []string
}

func probeOnce(conn *sshx.Conn, opt ProbeOptions) probeOnceResult {
	out, err := conn.ExecCapture(probeCommand(opt))
	if err != nil && strings.TrimSpace(out) == "" {
		return probeOnceResult{}
	}
	return parseProbeOutput(out)
}

// parseProbeOutput 解析探活命令的输出。
func parseProbeOutput(out string) probeOnceResult {
	r := probeOnceResult{}
	sections := map[string][]string{}
	var cur string
	lines := strings.Split(out, "\n")
	// 末尾的换行会切出一个空串，那不是日志内容。
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		switch strings.TrimSpace(line) {
		case "__PROC__":
			cur = "proc"
			continue
		case "__HTTP__":
			cur = "http"
			continue
		case "__LOGFILE__":
			cur = "logfile"
			continue
		case "__LOGTAIL__":
			cur = "logtail"
			continue
		}
		if cur != "" {
			sections[cur] = append(sections[cur], line)
		}
	}
	r.proc = strings.TrimSpace(strings.Join(sections["proc"], "\n"))
	r.http = strings.TrimSpace(strings.Join(sections["http"], ""))
	r.logFile = strings.TrimSpace(strings.Join(sections["logfile"], ""))
	r.logTail = sections["logtail"]
	return r
}

// probeCommand 拼出一次探活要执行的 shell 命令。
//
// 一次 SSH 往返拿全三样信息，避免每轮探活开好几个连接。
func probeCommand(opt ProbeOptions) string {
	dir := strings.ReplaceAll(strings.TrimSpace(opt.Dir), "\\", "/")
	if dir == "" {
		dir = "."
	}
	jar := strings.TrimSpace(opt.JarName)

	// 进程匹配：pgrep 不一定带 -F，退回 ps + grep。
	procCmd := "true"
	if jar != "" {
		procCmd = fmt.Sprintf(
			"pgrep -afF -- %s 2>/dev/null || ps -ef 2>/dev/null | grep -F -- %s | grep -v grep || true",
			shQuote(jar), shQuote(jar))
	}

	// 健康检查：远端 curl 优先，其次 wget，都没有就标记 NOCURL。
	httpCmd := "echo NOCURL"
	if u := strings.TrimSpace(opt.URL); u != "" {
		httpCmd = fmt.Sprintf(
			"if command -v curl >/dev/null 2>&1; then curl -s -o /dev/null -w '%%{http_code}' -m 5 %s; echo; "+
				"elif command -v wget >/dev/null 2>&1; then if wget -q -O /dev/null -T 5 %s; then echo 200; else echo 000; fi; "+
				"else echo NOCURL; fi",
			shQuote(u), shQuote(u))
	}

	// 日志文件：配了就用它，没配就在远端目录里挑最近修改的那个。
	logFind := "ls -1t *.log nohup.out 2>/dev/null | head -1"
	if f := strings.TrimSpace(opt.LogFile); f != "" {
		f = strings.ReplaceAll(f, "\\", "/")
		if !strings.HasPrefix(f, "/") {
			f = dir + "/" + f
		}
		logFind = fmt.Sprintf("printf %%s\\n %s", shQuote(f))
	}

	script := fmt.Sprintf(`{
  echo '__PROC__'
  %s
  echo '__HTTP__'
  %s
  echo '__LOGFILE__'
  _f=$(%s)
  echo "$_f"
  echo '__LOGTAIL__'
  if [ -n "$_f" ]; then tail -n %d "$_f" 2>/dev/null || true; fi
}`, procCmd, httpCmd, logFind, probeLogLines)

	return fmt.Sprintf("cd %s && %s", shQuote(dir), script)
}
