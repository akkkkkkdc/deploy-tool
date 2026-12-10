package deploy

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"deploytool/internal/sshx"
)

// 线上进程存活检查。
//
// 为什么要两条路：
//
//  1. 部署目录里的 pid 文件（application.pid / app.pid / run.pid）——
//     有就读 pid，再 kill -0 探一下（只做存在性检查，不发信号）。
//  2. 没有 pid 文件时，按 jar 名扫进程（/proc 优先，退回 ps）——
//     工具自带的启动脚本模板就是按端口找进程的（ps -ef | grep $PORT），
//     很多用户的部署目录里**根本没有 pid 文件**。
//     只认 pid 文件的话，对这些用户永远只能回答「不知道」。
//
// 扫进程用的脚本和探活（probe.go）里那段是同一套写法 —— 那边已经在
// 真实服务器上跑过很久了，不要另发明一套。

// livenessScanTemplate 扫出「跑着这个 jar 的 java 进程」+ 它在听的端口。
//
// 输出两行：
//
//	__DT_PID__ <pid 或空>
//	__DT_PORTS__ <端口列表，空格分隔>
const livenessScanTemplate = `{
_dir=@DIR@
_jar=@JAR@
_pid=""
for _d in /proc/[0-9]*; do
  [ -r "$_d/comm" ] || continue
  read -r _c < "$_d/comm" 2>/dev/null
  case "$_c" in java*) ;; *) continue ;; esac
  if tr '\0' ' ' < "$_d/cmdline" 2>/dev/null | grep -qF -- "$_jar"; then
    _cwd=$(readlink "$_d/cwd" 2>/dev/null)
    if [ -n "$_cwd" ] && [ "$_cwd" = "$_dir" ]; then _pid=${_d#/proc/}; break; fi
    [ -z "$_pid" ] && _pid=${_d#/proc/}
  fi
done
if [ -z "$_pid" ]; then
  _pid=$(ps -eo pid=,comm=,args= 2>/dev/null | awk -v j="$_jar" '$2 ~ /java/ && index($0,j) {print $1}' | head -1)
fi
echo "__DT_PID__ $_pid"
_ports=""
if [ -n "$_pid" ]; then
  _ports=$( (ss -lntp 2>/dev/null | grep -F "pid=$_pid,"; netstat -lntp 2>/dev/null | grep -F "$_pid/") 2>/dev/null | awk '{print $4}' | sed 's/.*://' | grep -E '^[0-9]+$' | sort -u | tr '\n' ' ')
fi
echo "__DT_PORTS__ $_ports"
}`

// scanRemoteProcess 扫进程，返回 pid 与监听端口。
func scanRemoteProcess(conn *sshx.Conn, dir, jarName string) (int, []int) {
	jar := strings.TrimSpace(jarName)
	if jar == "" {
		return 0, nil
	}
	script := strings.NewReplacer(
		"@DIR@", shQuote(strings.TrimSpace(dir)),
		"@JAR@", shQuote(jar),
	).Replace(livenessScanTemplate)

	out, err := conn.ExecCaptureCtx(context.Background(), script, probeExecTimeout)
	if err != nil && strings.TrimSpace(out) == "" {
		return 0, nil
	}
	return parseLivenessOutput(out)
}

// parseLivenessOutput 解析扫描脚本的输出。
func parseLivenessOutput(out string) (int, []int) {
	pid := 0
	var ports []int
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "__DT_PID__"):
			v := strings.TrimSpace(strings.TrimPrefix(line, "__DT_PID__"))
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				pid = n
			}
		case strings.HasPrefix(line, "__DT_PORTS__"):
			for _, f := range strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, "__DT_PORTS__"))) {
				if n, err := strconv.Atoi(f); err == nil && n > 0 && n < 65536 {
					ports = append(ports, n)
				}
			}
		}
	}
	return pid, ports
}

// CheckRemoteProcess 查远端应用进程还在不在。
//
// jarName 传应用的 jar 文件名 —— 没有它就没法按进程名扫。
//
// 返回值里的 Source 说明「凭什么这么判断的」：
//   - "pid 文件"：部署目录里有 pid 文件，kill -0 探过；
//   - "进程扫描"：没有 pid 文件，按 jar 名扫到了 java 进程。
func CheckRemoteProcess(conn *sshx.Conn, dir, jarName string) RemoteProcessStatus {
	// Ports 一定要是非 nil 的空切片：nil 序列化成 JSON 的 null，
	// 前端 st.ports.length 会抛异常，整个界面白掉。
	st := RemoteProcessStatus{Ports: []int{}}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		st.Note = "未配置远端部署目录"
		return st
	}

	// ── 1. pid 文件 ────────────────────────────────────────────────────────
	for _, name := range []string{"application.pid", "app.pid", "run.pid"} {
		full := sshx.JoinRemote(dir, name)
		data, err := conn.ReadFile(full, 64)
		if err != nil {
			continue
		}
		pid, perr := strconv.Atoi(strings.TrimSpace(string(data)))
		if perr != nil || pid <= 0 {
			continue
		}
		st.Source = "pid 文件"
		st.PIDFile = name
		st.PID = pid
		// kill -0 只做权限/存在性检查，不发信号。
		out, err := conn.ExecCaptureCtx(context.Background(),
			fmt.Sprintf("kill -0 %d 2>/dev/null && echo alive || echo dead", pid), probeExecTimeout)
		if err == nil {
			if strings.TrimSpace(out) == "alive" {
				st.Alive = true
				st.Note = "进程在运行"
			} else {
				st.Note = "pid 文件还在，但进程已经不在了"
			}
		} else {
			st.Note = "无法确认进程状态"
		}
		return st
	}

	// ── 2. 扫进程 ──────────────────────────────────────────────────────────
	//
	// 没有 pid 文件不代表进程没跑 —— 官方启动脚本模板就是按端口找进程的。
	// 所以这里再扫一遍：按 jar 名找跑着它的 java 进程。
	pid, ports := scanRemoteProcess(conn, dir, jarName)
	st.Source = "进程扫描"
	st.PID = pid
	st.Ports = ports
	if pid > 0 {
		st.Alive = true
		st.Note = "进程在运行"
		if len(ports) > 0 {
			st.Note = fmt.Sprintf("进程在运行，监听 %s", portListText(ports))
		}
		return st
	}
	if strings.TrimSpace(jarName) == "" {
		st.Note = "没有 pid 文件，也没配置 jar 名，无法确认进程状态"
		return st
	}
	st.Note = "没有 pid 文件，也扫不到跑着这个 jar 的进程"
	return st
}

// portList 把端口列表拼成 "9500, 8080" 这样的文本。
func portListText(ports []int) string {
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		parts = append(parts, strconv.Itoa(p))
	}
	return strings.Join(parts, ", ")
}
