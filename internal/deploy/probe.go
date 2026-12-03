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
	// probeLogScan 一次抓多少行日志用于判定（比展示的多）。
	probeLogScan = 300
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
	// LogPath 启动**之前**解析出的日志文件绝对路径（可选）。
	// 探活时用它判断「当前读到的这个日志是不是本次启动写的那个」。
	LogPath string
	// LogSize 启动之前 LogPath 那个文件的大小（字节）。
	//
	// 用途：只读本次启动新写出来的内容。
	// 用户自己的脚本如果用 >> 追加日志，上一轮的 "Started X in 12 seconds"
	// 还留在文件里 —— 不做偏移就会把旧内容当成本次启动成功的证据。
	LogSize int64
	// Port 服务端口（可选）。用户填了就优先用它判定就绪。
	Port int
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
	// Source 判定来源：log / http / port。
	//
	// 只有 log（应用自己在日志里报告了启动完成）这一层能给出**真实**的启动耗时；
	// http 与 port 只能说明"它已经起来了"，那一刻离真正的启动完成可能还差很远。
	Source string
	// Port 判定用的端口（0 = 没拿到）。
	Port int
	// PID 应用进程号（0 = 还没出现）。
	PID int
	// LogTail 远端日志尾部，失败时打出来给用户看。
	LogTail []string
	// LogStartupText 从日志里读到的启动耗时描述。
	// Spring Boot 会打印 "Started Xxx in 12.345 seconds"，这是最精确的启动耗时。
	LogStartupText string
}

// startedRe 匹配 Spring Boot 的启动完成日志：
// "Started ApplicationName in 12.345 seconds"
var startedRe = regexp.MustCompile(`(?i)Started\s+(\S+)\s+in\s+([\d.]+)\s+seconds`)

// logPortRe 匹配应用自报的监听端口：
//
//	Tomcat started on port(s): 8080 (http)
//	Netty started on port(s): 8080
//	Undertow started on port(s) 8080
var logPortRe = regexp.MustCompile(`(?i)started on port\(?s?\)?[^0-9]{0,4}([0-9]{2,5})`)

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
//  3. **端口**在监听 —— 这个 jar 真的起来了。端口从三个地方拿：
//     用户在应用配置里填的、日志里应用自报的、该进程实际持有的。
//
// 「进程存在」**不算**就绪 —— nohup 一执行进程就有了，但 Spring 上下文
// 可能还要十几秒才起来，那时端口还没监听。按进程判定等于没探。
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
		res.PID = one.pid

		alive, reason, startupText, source := judge(one)
		if alive {
			res.Alive = true
			res.StartupMs = time.Since(started).Milliseconds()
			res.Reason = reason
			res.Source = source
			res.LogStartupText = startupText
			res.Port = one.readyPort()
			logf("ok", "  探活通过（第 %d/%d 次）：%s", attempt, maxAttempts, reason)
			if secs := startupSeconds(startupText); secs > 0 {
				logf("ok", "  应用自身报告的启动耗时：%.1f 秒", secs)
			} else {
				logf("info", "  说明：本次是按「%s」判定就绪的，不是应用自报的启动耗时", sourceText(source))
			}
			return res
		}

		// 没起来。把这一轮看到的东西说清楚，别只丢一句「未就绪」。
		res.Reason = reason
		res.Port = one.readyPort()
		if one.pid > 0 {
			logf("info", "  应用进程已启动 (PID %d)，%s", one.pid, one.waitingFor())
		} else {
			logf("info", "  第 %d/%d 次探活未通过：%s", attempt, maxAttempts, reason)
		}
		if hit := findFailureHint(one.logTail); hit != "" {
			res.Reason = "检测到启动失败：" + hit
			logf("warn", "  日志里已有明确的失败信息：%s", hit)
		}
		res.LogTail = one.logTail
	}

	res.StartupMs = time.Since(started).Milliseconds()
	return res
}

// judge 对一次探活的结果做判定。
//
// 返回：是否已启动 / 判定依据 / 日志里的启动耗时描述 / 判定来源。
//
// 判定从强到弱：日志关键字 > 健康检查 > 端口监听。
func judge(one probeOnceResult) (alive bool, reason string, startupText string, source string) {
	// ① 日志里有启动完成关键字 —— 最强，还能顺带给出精确的启动耗时。
	if m := startedRe.FindStringSubmatch(strings.Join(one.logTail, "\n")); m != nil {
		return true, fmt.Sprintf("日志确认启动完成：%s", m[0]), m[0], "log"
	}
	// ② 健康检查 URL 可用。
	if one.http != "" && one.http != "NOCURL" && one.http != "000" && one.http != "-" {
		if code, err := strconv.Atoi(one.http); err == nil && code >= 200 && code < 400 {
			return true, fmt.Sprintf("健康检查返回 %d", code), "", "http"
		}
	}
	// ③ 端口在监听 —— 这个 jar 真的起来了。
	if p := one.listeningPort(); p > 0 {
		return true, fmt.Sprintf("端口 %d 已经开始监听", p), "", "port"
	}
	return false, one.notReadyReason(), "", ""
}

// sourceText 把判定来源翻译成人话。
func sourceText(source string) string {
	switch source {
	case "log":
		return "日志自报"
	case "http":
		return "健康检查"
	case "port":
		return "端口监听"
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

// parseLogPort 从日志里解析应用自报的监听端口。解析不到返回 0。
//
// 用于远端 sed 解析失败时的兜底，也用于给出更清楚的等待提示。
func parseLogPort(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if m := logPortRe.FindStringSubmatch(lines[i]); m != nil {
			if p, err := strconv.Atoi(m[1]); err == nil && p > 0 && p < 65536 {
				return p
			}
		}
	}
	return 0
}

// ─── 一次探活的数据 ──────────────────────────────────────────────────────────

// portState 一个候选端口的状态。
type portState struct {
	// Port 端口号。
	Port int
	// Listening 这个端口有没有在 LISTEN 状态。
	Listening bool
	// HTTP curl/wget 探到的响应码（"-" = 没探 / 没装 curl）。
	HTTP string
}

// probeOnceResult 一次探活拿到的全部信息。
type probeOnceResult struct {
	// pid 应用进程号（0 = 还没出现）。
	pid int
	// ports 候选端口及其状态。
	ports []portState
	// http 健康检查响应码。
	http string
	// logFile 实际读的日志文件。
	logFile string
	// logTail 日志内容（本次启动新写出来的部分）。
	logTail []string
}

// responds 这个端口有没有真的回过 HTTP。
// 没装 curl / wget 时无从知道，返回 false。
func (p portState) responds() bool {
	switch p.HTTP {
	case "", "-", "000", "NOCURL":
		return false
	}
	return true
}

// listeningPort 在监听的端口。
//
// 一个进程可能同时监听好几个端口（业务端口 + 管理端口 + 随机端口）。
// 优先挑**真的回过 HTTP** 的那个 —— 那才是应用对外服务的那个。
// 全都不回 HTTP 也照样算就绪：socket 已经 LISTEN，说明应用起来了。
func (r probeOnceResult) listeningPort() int {
	for _, p := range r.ports {
		if p.Listening && p.responds() {
			return p.Port
		}
	}
	for _, p := range r.ports {
		if p.Listening {
			return p.Port
		}
	}
	return 0
}

// readyPort 用来展示的端口：优先在监听的，其次候选里第一个。
func (r probeOnceResult) readyPort() int {
	if p := r.listeningPort(); p > 0 {
		return p
	}
	for _, p := range r.ports {
		return p.Port
	}
	return 0
}

// waitingFor 说明「还在等什么」，让人知道探活不是卡死。
func (r probeOnceResult) waitingFor() string {
	if p := r.listeningPort(); p > 0 {
		return fmt.Sprintf("端口 %d 已经在监听", p)
	}
	if p := parseLogPort(r.logTail); p > 0 {
		return fmt.Sprintf("但端口 %d 还没开始监听", p)
	}
	if len(r.ports) > 0 {
		return fmt.Sprintf("但候选端口 %s 都还没开始监听", portList(r.ports))
	}
	return "但还没发现它监听任何端口（等它把服务端口开起来）"
}

// portList 把候选端口列成 "8080, 8443"。
func portList(ports []portState) string {
	seen := map[int]bool{}
	out := make([]string, 0, len(ports))
	for _, p := range ports {
		if seen[p.Port] {
			continue
		}
		seen[p.Port] = true
		out = append(out, strconv.Itoa(p.Port))
	}
	return strings.Join(out, ", ")
}

// notReadyReason 没就绪时给出一句能看懂的话。
func (r probeOnceResult) notReadyReason() string {
	if r.pid <= 0 {
		return "应用进程尚未出现"
	}
	if p := r.listeningPort(); p > 0 {
		return fmt.Sprintf("端口 %d 已经在监听但健康检查没通过", p)
	}
	if p := parseLogPort(r.logTail); p > 0 {
		return fmt.Sprintf("进程已启动 (PID %d)，但端口 %d 还没开始监听", r.pid, p)
	}
	if len(r.ports) > 0 {
		return fmt.Sprintf("进程已启动 (PID %d)，但端口 %s 都还没开始监听", r.pid, portList(r.ports))
	}
	return fmt.Sprintf("进程已启动 (PID %d)，但没发现它监听任何端口", r.pid)
}

// probeOnce 执行一次探活，一条 SSH 命令拿全所有信息。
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
		case "__PID__":
			cur = "pid"
			continue
		case "__PORTS__":
			cur = "ports"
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
	for _, l := range sections["pid"] {
		if v, err := strconv.Atoi(strings.TrimSpace(l)); err == nil && v > 0 {
			r.pid = v
			break
		}
	}
	for _, l := range sections["ports"] {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		// 格式： 端口:是否在监听:HTTP 响应码
		parts := strings.Split(l, ":")
		if len(parts) < 2 {
			continue
		}
		p, err := strconv.Atoi(parts[0])
		if err != nil || p <= 0 || p > 65535 {
			continue
		}
		st := portState{Port: p, Listening: parts[1] == "1", HTTP: "-"}
		if len(parts) >= 3 {
			st.HTTP = parts[2]
		}
		r.ports = append(r.ports, st)
	}
	r.http = strings.TrimSpace(strings.Join(sections["http"], ""))
	r.logFile = strings.TrimSpace(strings.Join(sections["logfile"], ""))
	r.logTail = sections["logtail"]
	return r
}

// ─── 远端命令 ────────────────────────────────────────────────────────────────

// probeScriptTemplate 一次探活要跑的 shell 脚本。
//
// 用 @TOKEN@ 占位，由 strings.NewReplacer 替换 —— 脚本里有 % 和 {} ，
// 用 fmt.Sprintf 会被转义规则坑到。
//
// 一次 SSH 往返把进程 / 端口 / 健康检查 / 日志全拿回来，
// 避免每轮探活开好几个连接。
const probeScriptTemplate = `{
_dir=@DIR@
_jar=@JAR@
_logpath=@LOGPATH@
echo '__PID__'
_pid=""
_pid_any=""
for _d in /proc/[0-9]*; do
  _c=$(cat "$_d/comm" 2>/dev/null)
  case "$_c" in java*) ;; *) continue ;; esac
  if tr '\0' ' ' < "$_d/cmdline" 2>/dev/null | grep -qF -- "$_jar"; then
    [ -z "$_pid_any" ] && _pid_any=${_d#/proc/}
    _cwd=$(readlink "$_d/cwd" 2>/dev/null)
    if [ -n "$_cwd" ] && [ "$_cwd" = "$_dir" ]; then _pid=${_d#/proc/}; break; fi
  fi
done
if [ -z "$_pid" ]; then
  _pid="$_pid_any"
  if [ -z "$_pid" ]; then
    _pid=$(ps -eo pid=,comm=,args= 2>/dev/null | awk -v j="$_jar" '$2 ~ /java/ && index($0,j) {print $1}' | head -1)
  fi
fi
echo "$_pid"

echo '__LOGFILE__'
_logfile=@LOGFILE@
if [ -z "$_logfile" ]; then
  _f=$(ls -1t *.log nohup.out 2>/dev/null | head -1)
  [ -n "$_f" ] && _logfile="$_dir/$_f"
fi
echo "$_logfile"

echo '__LOGTAIL__'
_off=0
if [ -n "$_logfile" ] && [ -f "$_logfile" ]; then
  _cur=$(wc -c < "$_logfile" 2>/dev/null | tr -d ' ')
  if [ "$_logfile" = "$_logpath" ] && [ -n "$_cur" ] && [ "$_cur" -ge "@LOGSIZE@" ]; then
    _off=@LOGSIZE@
  fi
fi
_log=""
if [ -n "$_logfile" ] && [ -f "$_logfile" ]; then
  _log=$(tail -c +$((_off+1)) "$_logfile" 2>/dev/null | tail -n @LOGLINES@)
  [ -n "$_log" ] && printf '%s\n' "$_log"
fi

echo '__PORTS__'
_laddr=$( (ss -lnt 2>/dev/null | awk 'NR>1 {print $4}'; netstat -lnt 2>/dev/null | awk 'NR>2 {print $4}') 2>/dev/null)
_is_listening() {
  for _a in $_laddr; do
    case "$_a" in
      *:*) [ "${_a##*:}" = "$1" ] && return 0 ;;
      *)   [ "$_a" = "$1" ] && return 0 ;;
    esac
  done
  return 1
}
_cands=""
[ -n "@USERPORT@" ] && _cands="@USERPORT@"
_logport=$(printf '%s\n' "$_log" | grep -i 'started on port' | tr 'A-Z' 'a-z' | sed 's/.*started on port[^0-9]*\([0-9][0-9]*\).*/\1/' | head -1)
[ -n "$_logport" ] && _cands="$_cands $_logport"
if [ -n "$_pid" ]; then
  _pp=$( (ss -lntp 2>/dev/null | grep -F "pid=$_pid," | awk '{print $4}'; netstat -lntp 2>/dev/null | grep -F "$_pid/" | awk '{print $4}') 2>/dev/null)
  for _a in $_pp; do
    _p=${_a##*:}
    case "$_p" in ''|*[!0-9]*) continue ;; esac
    _cands="$_cands $_p"
  done
fi
_seen=""
for _p in $_cands; do
  case " $_seen " in *" $_p "*) continue ;; esac
  _seen="$_seen $_p"
  _lis=0
  _is_listening "$_p" && _lis=1
  _code="-"
  if command -v curl >/dev/null 2>&1; then
    _code=$(curl -s -o /dev/null -w '%{http_code}' -m 3 "http://127.0.0.1:$_p/" 2>/dev/null)
    [ -z "$_code" ] && _code="-"
  elif command -v wget >/dev/null 2>&1; then
    if wget -q -O /dev/null -T 3 "http://127.0.0.1:$_p/" 2>/dev/null; then _code=200; else _code=000; fi
  fi
  echo "$_p:$_lis:$_code"
done

echo '__HTTP__'
@HTTPCMD@
}`

// probeCommand 拼出一次探活要执行的 shell 命令。
func probeCommand(opt ProbeOptions) string {
	dir := strings.ReplaceAll(strings.TrimSpace(opt.Dir), "\\", "/")
	if dir == "" {
		dir = "."
	}
	jar := strings.TrimSpace(opt.JarName)

	// 日志文件：配了就用它，没配就在远端目录里挑最近修改的那个。
	logFile := strings.TrimSpace(opt.LogFile)
	if logFile != "" {
		logFile = strings.ReplaceAll(logFile, "\\", "/")
		if !strings.HasPrefix(logFile, "/") {
			logFile = dir + "/" + logFile
		}
	}
	logPath := strings.ReplaceAll(strings.TrimSpace(opt.LogPath), "\\", "/")

	// 健康检查：远端 curl 优先，其次 wget，都没有就标记 NOCURL。
	httpCmd := "echo -"
	if u := strings.TrimSpace(opt.URL); u != "" {
		httpCmd = fmt.Sprintf(
			"if command -v curl >/dev/null 2>&1; then curl -s -o /dev/null -w '%%{http_code}' -m 5 %s; echo; "+
				"elif command -v wget >/dev/null 2>&1; then if wget -q -O /dev/null -T 5 %s; then echo 200; else echo 000; fi; "+
				"else echo NOCURL; fi",
			shQuote(u), shQuote(u))
	}

	userPort := ""
	if opt.Port > 0 && opt.Port < 65536 {
		userPort = strconv.Itoa(opt.Port)
	}
	logSize := opt.LogSize
	if logSize < 0 {
		logSize = 0
	}

	script := strings.NewReplacer(
		"@JAR@", shQuote(jar),
		"@DIR@", shQuote(dir),
		"@LOGFILE@", shQuote(logFile),
		"@LOGPATH@", shQuote(logPath),
		"@LOGSIZE@", strconv.FormatInt(logSize, 10),
		"@LOGLINES@", strconv.Itoa(probeLogScan),
		"@USERPORT@", userPort,
		"@HTTPCMD@", httpCmd,
	).Replace(probeScriptTemplate)

	return fmt.Sprintf("cd %s && %s", shQuote(dir), script)
}

// resolveRemoteLog 解析远端部署目录里实际会被写入的日志文件，返回路径和当前大小。
//
// 在**启动之前**调用一次，把「这次启动会往哪个文件写、写之前它多大」记下来。
// 探活时据此只读本次新增的内容 —— 否则上一轮启动留下的
// "Started X in 12 seconds" 会把探活骗过去。
func resolveRemoteLog(conn *sshx.Conn, dir, logFile string) (path string, size int64) {
	dir = strings.ReplaceAll(strings.TrimSpace(dir), "\\", "/")
	if dir == "" {
		dir = "."
	}
	logFile = strings.TrimSpace(logFile)
	if logFile != "" {
		logFile = strings.ReplaceAll(logFile, "\\", "/")
		if !strings.HasPrefix(logFile, "/") {
			logFile = dir + "/" + logFile
		}
	}
	cmd := fmt.Sprintf(`cd %s && {
  _dir=%s
  _f=%s
  if [ -z "$_f" ]; then
    _x=$(ls -1t *.log nohup.out 2>/dev/null | head -1)
    [ -n "$_x" ] && _f="$_dir/$_x"
  fi
  echo "$_f"
  if [ -n "$_f" ] && [ -f "$_f" ]; then wc -c < "$_f" 2>/dev/null | tr -d ' '; echo; fi
}`, shQuote(dir), shQuote(dir), shQuote(logFile))

	out, err := conn.ExecCapture(cmd)
	if err != nil {
		return "", 0
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) == 0 {
		return "", 0
	}
	path = strings.TrimSpace(lines[0])
	if len(lines) > 1 {
		if n, err := strconv.ParseInt(strings.TrimSpace(lines[1]), 10, 64); err == nil {
			size = n
		}
	}
	return path, size
}
