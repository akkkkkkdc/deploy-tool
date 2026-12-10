package deploy

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"deploytool/internal/sshx"
)

// 部署前的「同名进程基线」。
//
// 为什么需要它：线上可能同时留着上一版的老进程。老进程还占着服务端口时，
// 新版本绑不上这个端口、起来就退 —— 而探活如果只看"这个端口有没有在监听"，
// 就会把老进程的端口当成本次启动成功的证据，报出一个假的「部署成功」。
//
// 所以在跑启动命令**之前**先扫一次，把当时已经在跑的同名进程记下来。
// 探活时拿它做对照：占着端口的进程不在基线里，才是这次新起的。

// BaselineApp 部署启动之前就已经在跑的同名应用进程。
type BaselineApp struct {
	// PID 进程号。
	PID int
	// Ports 这个进程占着的监听端口（拿不到就是空 —— 远端没权限看别人的占口）。
	Ports []int
}

// baselinePIDs 把基线里的进程号列出来。
func baselinePIDs(b []BaselineApp) []int {
	out := make([]int, 0, len(b))
	for _, a := range b {
		out = append(out, a.PID)
	}
	return out
}

// baselineScriptTemplate 扫一遍远端「属于这个应用的」java 进程。
//
// 认一个进程算不算「这个应用」，用两条：
//   - 命令行里带着这个 jar；
//   - 或者工作目录就是这个部署目录（jar 改名时靠这条认出来）。
//
// 输出的每一行是：进程号 + 它占着的监听端口（空格分隔，可能为空）。
//
// 只看 /proc —— 没有 /proc 的机器（少见）走 ps 兜底。
// 端口占用者从 ss -p / netstat -p 里取，需要 root 才看得到别人的进程。
const baselineScriptTemplate = `{
_dir=@DIR@
_jar=@JAR@
_owners=$( (ss -lntp 2>/dev/null; netstat -lntp 2>/dev/null) | awk '
  { if (NF < 4) next
    if ($1 != "LISTEN" && $6 != "LISTEN") next
    n = split($4, a, ":"); if (n < 2) next
    p = a[n]; if (p !~ /^[0-9]+$/) next
    pid = ""
    for (i = 5; i <= NF; i++) {
      if ($i ~ /pid=[0-9]+/) {
        s = $i; sub(/^.*pid=/, "", s); sub(/[^0-9].*$/, "", s)
        if (s != "") { pid = s; break }
      }
    }
    if (pid == "" && NF >= 7 && $7 ~ /^[0-9]+\//) {
      s = $7; sub(/\/.*$/, "", s); if (s ~ /^[0-9]+$/) pid = s
    }
    if (pid != "") print p ":" pid
  }')
echo '__BASE__'
_found=""
# 部署目录的真实路径 —— 目录里带软链时 /proc/<pid>/cwd 给的是真实路径。
_realdir=$(readlink -f "$_dir" 2>/dev/null)
for _d in /proc/[0-9]*; do
  _c=""
  [ -r "$_d/comm" ] || continue
  read -r _c < "$_d/comm" 2>/dev/null
  case "$_c" in java*) ;; *) continue ;; esac
  _cwd=$(readlink "$_d/cwd" 2>/dev/null)
  _match=0
  if tr '\0' ' ' < "$_d/cmdline" 2>/dev/null | grep -qF -- "$_jar"; then _match=1; fi
  # jar 改名时（版本号变了）上一版进程的命令行里没有新 jar 名，
  # 只按名字找就找不着它 —— 基线恒为空，老进程占着端口时会被当成
  # 「认不出占用者」，又回到「端口在监听就算成功」的老毛病。
  #
  # 补一条「工作目录 == 部署目录」：同一个应用就是从这个目录起的。
  if [ "$_match" = "0" ] && [ -n "$_cwd" ]; then
    if [ "$_cwd" = "$_dir" ]; then _match=1; fi
    if [ "$_match" = "0" ] && [ -n "$_realdir" ] && [ "$_cwd" = "$_realdir" ]; then _match=1; fi
  fi
  if [ "$_match" = "1" ]; then
    _p=${_d#/proc/}
    _found="$_found $_p"
    _pp=""
    for _o in $_owners; do
      case "$_o" in
        *":$_p") _pp="$_pp ${_o%%:*}" ;;
      esac
    done
    echo "$_p$_pp"
  fi
done
if [ -z "$_found" ]; then
  # 没有 /proc 的机器（少见）退回 ps，同样放宽：带 jar 名或带部署目录都算。
  ps -eo pid=,comm=,args= 2>/dev/null | awk -v j="$_jar" -v d="$_dir" '$2 ~ /java/ && (index($0,j) || (length(d) > 4 && index($0,d))) {print $1}'
fi
}`

// baselineScript 拼出扫基线要跑的 shell 命令。
//
// 单独抽出来是为了能在测试里拿真的 shell 跑 —— 这段脚本是拼出来的字符串，
// 编译器跟 go vet 都发现不了它的毛病。
func baselineScript(dir, jarName string) string {
	return strings.NewReplacer(
		"@DIR@", shQuote(normalizeRemoteDir(dir)),
		"@JAR@", shQuote(strings.TrimSpace(jarName)),
	).Replace(baselineScriptTemplate)
}

// CaptureAppBaseline 部署启动之前扫一次远端「属于这个应用的」进程。
//
// 返回空切片（不是 nil）—— 调用方会直接遍历。
// 抓不到不算错：调用方会放宽探活判定，并在日志里说清楚。
func CaptureAppBaseline(ctx context.Context, conn *sshx.Conn, dir, jarName string) ([]BaselineApp, error) {
	out := []BaselineApp{}
	jarName = strings.TrimSpace(jarName)
	if jarName == "" {
		return out, fmt.Errorf("没有 jar 名，无法扫描同名进程")
	}
	nd := normalizeRemoteDir(dir)
	cmd := baselineScript(nd, jarName)

	raw, err := conn.ExecCaptureCtx(ctx, "cd "+shQuote(nd)+" && "+cmd, probeExecTimeout)
	if err != nil && strings.TrimSpace(raw) == "" {
		return out, err
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "__BASE__") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		item := BaselineApp{PID: pid, Ports: []int{}}
		for _, f := range fields[1:] {
			p, err := strconv.Atoi(f)
			if err != nil || p <= 0 || p > 65535 {
				continue
			}
			item.Ports = append(item.Ports, p)
		}
		out = append(out, item)
	}
	return out, nil
}

// portsText 把端口列表写成 "8080, 8443"。
func portsText(ports []int) string {
	out := make([]string, 0, len(ports))
	for _, p := range ports {
		out = append(out, strconv.Itoa(p))
	}
	return strings.Join(out, ", ")
}

// pidsText 把进程号列表写成 "31001, 129360"。
func pidsText(pids []int) string {
	out := make([]string, 0, len(pids))
	for _, p := range pids {
		out = append(out, strconv.Itoa(p))
	}
	return strings.Join(out, ", ")
}
