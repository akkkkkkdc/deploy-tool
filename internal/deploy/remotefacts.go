package deploy

import (
	"context"
	"fmt"
	"strings"

	"deploytool/internal/sshx"
)

// 远端实况采集：一次 SSH 往返拿回 CPU / 内存 / 磁盘 / Java 版本 / 端口占用。
//
// 为什么值得多花这一次往返：
//
//   - 部署失败最常见的两条原因是「磁盘满了」和「端口被别人占了」。
//     这两个在部署**之前**就能看出来 —— 早一秒知道，少白等三分钟探活。
//   - Spug 的监控中心、FinalShell 的服务器面板都有这一块。
//
// 采集全部走**一次**远端命令：远端起进程越少越好（每个命令都是一次 fork），
// 所以把十几条采集命令塞进一个脚本里，输出用标记分段。

const (
	// factsMarker 实况段的起始标记。
	factsMarker = "###DTFACTS###"
	// portMarker 端口段的起始标记。
	portMarker = "###DTPORT###"
)

// RemoteFacts 远端服务器的实况。
//
// 给前端的列表/切片字段一律用空切片起头 —— nil 序列化成 JSON 的 null，
// 前端 .length 会直接崩（这个坑已经踩过一次，见 docs 第十八节）。
type RemoteFacts struct {
	// Hostname 主机名。
	Hostname string `json:"hostname"`
	// OS 操作系统（发行版名，取不到时退回 uname -s）。
	OS string `json:"os"`
	// Kernel 内核版本。
	Kernel string `json:"kernel"`
	// Arch CPU 架构。
	Arch string `json:"arch"`
	// Cores CPU 核数。
	Cores int `json:"cores"`
	// LoadAvg 1/5/15 分钟负载。
	LoadAvg string `json:"loadAvg"`
	// Uptime 开机时长（秒，文本）。
	Uptime string `json:"uptime"`
	// JavaVersion 远端 java -version 的第一行（取不到就是空串）。
	JavaVersion string `json:"javaVersion"`
	// MemTotalMB 内存总量（MB）。
	MemTotalMB int64 `json:"memTotalMb"`
	// MemUsedMB 已用内存（MB）。
	MemUsedMB int64 `json:"memUsedMb"`
	// MemAvailableMB 可用内存（MB，不含 buff/cache 的口径）。
	MemAvailableMB int64 `json:"memAvailableMb"`
	// MemPercent 内存占用百分比。
	MemPercent int `json:"memPercent"`
	// DiskTotalMB 部署目录所在分区的总容量（MB）。
	DiskTotalMB int64 `json:"diskTotalMb"`
	// DiskUsedMB 已用空间（MB）。
	DiskUsedMB int64 `json:"diskUsedMb"`
	// DiskFreeMB 剩余空间（MB）。
	DiskFreeMB int64 `json:"diskFreeMb"`
	// DiskPercent 磁盘占用百分比。
	DiskPercent int `json:"diskPercent"`
	// DiskMount 部署目录所在的挂载点。
	DiskMount string `json:"diskMount"`
	// Notes 采集不到的项的说明（直接显示给用户看）。
	Notes []string `json:"notes"`
}

// PortCheck 端口占用检查结果。
type PortCheck struct {
	// Port 检查的端口。
	Port int `json:"port"`
	// InUse 这个端口有没有人在监听。
	InUse bool `json:"inUse"`
	// Listener 占用者的信息（进程名 / pid），取不到就是空串。
	Listener string `json:"listener"`
	// Source 靠什么判断的："ss" / "netstat" / "proc"（/proc/net/tcp）；空 = 判断不了。
	Source string `json:"source"`
	// Note 补充说明。
	Note string `json:"note"`
}

// CollectRemoteFacts 采集远端实况 + 端口占用。
//
// dir 是远端部署目录（磁盘信息按它所在的分区算），port 是要查的服务端口
// （0 = 不查端口）。
//
// 采集失败不当作错误 —— 拿不到 CPU 核数不代表服务器有问题。
// 只有连都连不上（输出全空）才返回错误。
func CollectRemoteFacts(ctx context.Context, conn *sshx.Conn, dir string, port int) (RemoteFacts, PortCheck, error) {
	out, err := conn.ExecCaptureCtx(ctx, remoteFactsScript(dir, port), probeExecTimeout)
	facts := parseRemoteFacts(out)
	pc := parseRemotePort(out, port)
	if err != nil && strings.TrimSpace(out) == "" {
		return facts, pc, fmt.Errorf("读取远端状态失败: %w", err)
	}
	return facts, pc, nil
}

// remoteFactsScript 生成采集脚本。
//
// 兼容两类远端：
//   - 常见 Linux（coreutils / procps / iproute2 齐全）；
//   - BusyBox / 精简镜像（没有 free、没有 ss）。
//
// 每项都写独立兜底，取不到就是空值 —— 宁可少一项，也不能让整次采集失败。
func remoteFactsScript(dir string, port int) string {
	var b strings.Builder
	b.WriteString("set +e\n")
	b.WriteString("echo '" + factsMarker + "'\n")
	b.WriteString(`printf 'HOSTNAME=%s\n' "$(hostname 2>/dev/null)"
printf 'KERNEL=%s\n' "$(uname -sr 2>/dev/null)"
printf 'ARCH=%s\n' "$(uname -m 2>/dev/null)"
printf 'CORES=%s\n' "$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 0)"
printf 'LOAD=%s\n' "$(cut -d' ' -f1-3 /proc/loadavg 2>/dev/null)"
printf 'UPTIME=%s\n' "$(cut -d' ' -f1 /proc/uptime 2>/dev/null)"
`)
	// 发行版名：/etc/os-release 的 PRETTY_NAME；没有就退回 uname -s。
	b.WriteString(`_os=$(sed -n 's/^PRETTY_NAME="\(.*\)"$/\1/p' /etc/os-release 2>/dev/null | head -n1)
[ -z "$_os" ] && _os=$(uname -s 2>/dev/null)
printf 'OS=%s\n' "$_os"
`)
	// java -version 报到 stderr；「not found」要当成"没有 java"而不是版本号。
	b.WriteString(`_java=$(java -version 2>&1 | head -n1)
case "$_java" in *"not found"*|*"not recognized"*|"") _java='' ;; esac
printf 'JAVA=%s\n' "$_java"
`)
	// 内存：优先 free -m，没有就从 /proc/meminfo 算。
	b.WriteString(`_mem=''
if command -v free >/dev/null 2>&1; then
  _mem=$(free -m 2>/dev/null | awk 'NR==2{print $2" "$3" "(NF>=7?$7:$4)}')
fi
if [ -z "$_mem" ]; then
  _mem=$(awk '/^MemTotal:/{t=$2} /^MemAvailable:/{a=$2} /^MemFree:/{f=$2} END{printf "%d %d %d", t/1024, (t-f)/1024, (a==""?f:a)/1024}' /proc/meminfo 2>/dev/null)
fi
printf 'MEM=%s\n' "$_mem"
`)
	// 磁盘：df -Pm（POSIX 输出一行一个文件系统）；精简镜像上 -P 不支持，退回 -km。
	b.WriteString(`_disk=$(df -Pm ` + shQuote(dir) + ` 2>/dev/null | awk 'NR==2{print $2" "$3" "$4" "$5" "$6}')
if [ -z "$_disk" ]; then
  _disk=$(df -km ` + shQuote(dir) + ` 2>/dev/null | awk 'NR==2{print $2" "$3" "$4" "$5" "$6}')
fi
printf 'DISK=%s\n' "$_disk"
`)
	b.WriteString("echo '" + portMarker + "'\n")

	if port > 0 {
		b.WriteString(`_src=''
_owner=''
if command -v ss >/dev/null 2>&1; then
  _src=ss
  _owner=$(ss -lntp 2>/dev/null | awk -v p=":` + fmt.Sprint(port) + `" '$4 ~ p"$" {print $NF; exit}')
elif command -v netstat >/dev/null 2>&1; then
  _src=netstat
  _owner=$(netstat -lntp 2>/dev/null | awk -v p=":` + fmt.Sprint(port) + `" '$4 ~ p"$" {print $NF; exit}')
elif [ -r /proc/net/tcp ]; then
  _src=proc
  _hex=$(printf '%04X' ` + fmt.Sprint(port) + `)
  if awk -v h=":$_hex" '$2 ~ h"$" && $4 == "0A" {found=1} END{exit !found}' /proc/net/tcp /proc/net/tcp6 2>/dev/null; then
    _owner='(从 /proc/net/tcp 看出在监听，取不到进程名)'
  fi
fi
_inuse=0
if [ -n "$_src" ]; then
  if [ "$_src" = proc ]; then
    [ -n "$_owner" ] && _inuse=1
  else
    [ -n "$_owner" ] && _inuse=1
  fi
fi
printf 'SRC=%s\n' "$_src"
printf 'INUSE=%s\n' "$_inuse"
printf 'OWNER=%s\n' "$_owner"
`)
	} else {
		b.WriteString("printf 'SRC=\\n'\nprintf 'INUSE=0\\n'\nprintf 'OWNER=\\n'\n")
	}
	return b.String()
}

// parseRemoteFacts 从采集输出里解析实况。
//
// 解析不出来就留空 + 一条 note —— 不猜、不填 0 冒充"真的是 0"。
func parseRemoteFacts(out string) RemoteFacts {
	kv := factSection(out, factsMarker)
	f := RemoteFacts{
		Hostname:    kv["HOSTNAME"],
		OS:          kv["OS"],
		Kernel:      kv["KERNEL"],
		Arch:        kv["ARCH"],
		Cores:       atoiOrZero(kv["CORES"]),
		LoadAvg:     kv["LOAD"],
		Uptime:      kv["UPTIME"],
		JavaVersion: kv["JAVA"],
		Notes:       []string{},
	}

	// **没有 java 不再报 note**（用户 12-08 明确要求去掉这一行）。
	//
	// 理由：启动脚本里自己 export JAVA_HOME 是常态，
	// java 根本不需要在 PATH 里 —— 这条提示在绝大多数机器上都是噪音，
	// 反而把真正该看的（磁盘、端口）挤下去了。
	// Java 版本本身照样显示（拿得到就显示），只是不再为"拿不到"多嘴。

	mem := strings.Fields(kv["MEM"])
	switch {
	case len(mem) >= 3:
		f.MemTotalMB = int64(atoiOrZero(mem[0]))
		f.MemUsedMB = int64(atoiOrZero(mem[1]))
		f.MemAvailableMB = int64(atoiOrZero(mem[2]))
		f.MemPercent = percentOf(f.MemUsedMB, f.MemTotalMB)
	default:
		f.Notes = append(f.Notes, "读不到远端内存信息")
	}

	disk := strings.Fields(kv["DISK"])
	switch {
	case len(disk) >= 4:
		f.DiskTotalMB = int64(atoiOrZero(disk[0]))
		f.DiskUsedMB = int64(atoiOrZero(disk[1]))
		f.DiskFreeMB = int64(atoiOrZero(disk[2]))
		f.DiskPercent = parsePercent(disk[3])
		if len(disk) >= 5 {
			f.DiskMount = strings.Join(disk[4:], " ")
		}
	default:
		f.Notes = append(f.Notes, "读不到远端磁盘信息（部署目录可能还不存在）")
	}

	return f
}

// parseRemotePort 从采集输出里解析端口占用。
func parseRemotePort(out string, port int) PortCheck {
	if port <= 0 {
		// 没指定端口就没什么可查的 —— 不能说成"端口空闲"。
		return PortCheck{Port: port, Note: "没有指定要查的端口"}
	}
	kv := factSection(out, portMarker)
	pc := PortCheck{
		Port:     port,
		InUse:    strings.TrimSpace(kv["INUSE"]) == "1",
		Listener: strings.TrimSpace(kv["OWNER"]),
		Source:   strings.TrimSpace(kv["SRC"]),
	}
	if pc.Source == "" {
		pc.Note = "远端没有 ss / netstat / /proc/net/tcp，判断不了端口占用"
	}
	return pc
}

// factSection 截出 out 里某个标记之后、下一个标记之前的 KEY=VALUE 段。
func factSection(out, marker string) map[string]string {
	res := map[string]string{}
	in := false
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimRight(ln, "\r")
		t := strings.TrimSpace(ln)
		if t == factsMarker || t == portMarker {
			in = t == marker
			continue
		}
		if !in {
			continue
		}
		i := strings.Index(ln, "=")
		if i <= 0 {
			continue
		}
		k := strings.TrimSpace(ln[:i])
		if k == "" {
			continue
		}
		res[k] = strings.TrimSpace(ln[i+1:])
	}
	return res
}

// percentOf 算出 used/total 的百分比（分母为 0 时返回 0）。
func percentOf(used, total int64) int {
	if total <= 0 {
		return 0
	}
	return int(used * 100 / total)
}

// parsePercent 解析 df 的 "85%" 这种文本。
func parsePercent(s string) int {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	return atoiOrZero(s)
}
