package deploy

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"deploytool/internal/sshx"
)

// LogSnapshot 部署启动**之前**，远端日志文件的样子。
//
// 为什么要有它：
//
// 用户自己的脚本常用 `>>` 追加日志，上一次启动的日志还留在文件里。
// 探活要判断「这次是不是启动成功了」，只能看**本次启动新写出来的部分** ——
// 不做偏移的话，旧日志里的 "Started X in 12 seconds" 会把探活骗过去。
//
// 失败时同理：只贴本次新增的日志，而不是整个日志文件。
//
// 用户的日志通常不在部署目录根下，而是在子目录里（<部署目录>/logs/，
// 再下面还有 logs/bak/ 归档），所以快照扫的是「部署目录往下 0~2 层」。
type LogSnapshot struct {
	// Files 候选日志文件（绝对路径）-> 快照时的大小（字节）。
	// 探活时文件大小减去这里的值，就是本次新增的字节数。
	Files map[string]int64
	// StartUnix 抓快照那一刻的远端时间（epoch 秒）。
	//
	// 用来判断「这个文件是不是本次部署动过的」——
	// 快照之后新建的文件、以及被轮转（mv 到 bak/）出来的文件，
	// 靠修改时间就能跟上一轮的遗留文件区分开。
	StartUnix int64
	// OK 快照命令是否成功执行。
	//
	// false 表示没抓到快照 —— 探活会退化成"按修改时间猜"，
	// 此时贴出来的日志可能混着上一轮的内容，界面上要提醒用户。
	OK bool
}

// logSnapshotMax 一次最多记多少个候选日志文件。
//
// 远端目录里可能有几百个历史日志（用户还喜欢按天归档），
// 全记下来会让探活命令变得很大，也没意义 —— 只关心本次会动的那些。
const logSnapshotMax = 60

// logGlobPatterns 远端部署目录里的候选日志文件（相对部署目录）。
//
// 用 shell 通配而不是 find：
// - find 的 -maxdepth 是 GNU 扩展，BusyBox 上没有
// - 通配符在每个 shell 上行为一致
//
// 覆盖 0~2 层：很多工程把日志放在 <部署目录>/logs/ 下，
// 再深一层（logs/bak/）是归档，靠修改时间过滤就够了。
//
// 注意：*.out 已经能匹配 nohup.out，所以这里不再单独列它 ——
// 列了会让同一个文件出现两次（远端脚本里按路径去重也白搭，
// 快照阶段还会白白记两条）。
var logGlobPatterns = []string{
	"*.log", "*.out",
	"*/*.log", "*/*.out",
	"*/*/*.log", "*/*/*.out",
}

// normalizeRemoteDir 把远端目录规整成 shell 里能直接拼路径的形式。
//
// 探活脚本和快照脚本都用它，两边算出来的绝对路径必须一模一样 ——
// 否则偏移量对不上，日志就读不到了。
func normalizeRemoteDir(dir string) string {
	dir = strings.TrimSpace(dir)
	dir = strings.ReplaceAll(dir, "\\", "/")
	if dir == "" {
		return "."
	}
	trimmed := strings.TrimRight(dir, "/")
	if trimmed == "" {
		// 原本就是 "/"（根目录），不能 Trim 成空。
		return "/"
	}
	return trimmed
}

// remoteAbsPath 把「相对部署目录的路径」拼成绝对路径。
//
// 跟远端脚本里的拼接方式保持一致（dir + "/" + rel），不能一个用
// path.Join 一个用字符串拼接 —— path.Join 会把 "./x" 规整成 "x"，
// 两边对不上，偏移量就失效了。
func remoteAbsPath(dir, rel string) string {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return dir
	}
	if strings.HasPrefix(rel, "/") {
		return rel
	}
	return dir + "/" + rel
}

// SnapshotRemoteLogs 抓一份远端部署目录的日志快照。
//
// 在**启动命令之前**调用。记下每个候选日志文件当时的大小，
// 探活时据此只取本次新增的内容。
//
// extraFile 是用户显式配置的日志文件（可选）。它可能不在部署目录下，
// 所以单独加进来一起记大小，否则它每次都会被当成「新增文件」。
//
// 抓不到不报错 —— 快照只是"锦上添花"的精确手段，
// 拿不到时探活退回"按文件修改时间"判断，照样能用。
func SnapshotRemoteLogs(ctx context.Context, conn *sshx.Conn, dir, extraFile string) LogSnapshot {
	snap := LogSnapshot{Files: map[string]int64{}}
	dir = normalizeRemoteDir(dir)

	out, err := conn.ExecCaptureCtx(ctx, "cd "+shQuote(dir)+" && "+snapshotScript(dir, extraFile), probeExecTimeout)
	if err != nil && strings.TrimSpace(out) == "" {
		return snap
	}
	snap.OK = true

	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "__TS__") {
			if n, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(trimmed, "__TS__")), 10, 64); err == nil {
				snap.StartUnix = n
			}
			continue
		}
		// 格式： <字节数>\t<绝对路径>
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		if err != nil || size < 0 {
			continue
		}
		abs := strings.TrimSpace(parts[1])
		if abs == "" {
			continue
		}
		snap.Files[abs] = size
		if len(snap.Files) >= logSnapshotMax {
			break
		}
	}
	return snap
}

// snapshotScript 抓快照用的远端脚本。
//
// 一次远端命令把「每个候选日志文件当时的大小」和「当前时间」都拿回来。
// 输出两段：
//
//	__TS__ 1765000000
//	<字节数>\t<绝对路径>       （每个文件一行）
func snapshotScript(dir, extraFile string) string {
	var b strings.Builder
	b.WriteString("{\n")
	b.WriteString("_dir=" + shQuote(dir) + "\n")
	b.WriteString("echo \"__TS__ $(date +%s 2>/dev/null)\"\n")
	b.WriteString("for _f in " + strings.Join(logGlobPatterns, " ") + " " + shQuote(strings.TrimSpace(extraFile)) + "; do\n")
	b.WriteString("  [ -f \"$_f\" ] || continue\n")
	b.WriteString("  case \"$_f\" in\n")
	b.WriteString("    /*) _abs=\"$_f\" ;;\n")
	b.WriteString("    *)  _abs=\"$_dir/$_f\" ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("  _sz=$(wc -c < \"$_abs\" 2>/dev/null | tr -d ' ')\n")
	b.WriteString("  case \"$_sz\" in ''|*[!0-9]*) _sz=0 ;; esac\n")
	b.WriteString("  printf '%s\\t%s\\n' \"$_sz\" \"$_abs\"\n")
	b.WriteString("done\n")
	b.WriteString("}")
	return b.String()
}

// shell 将快照序列化成 shell 里能读的「路径|大小」多行文本。
//
// 用换行分隔、竖线分字段：路径里出现空格没问题（整段包在单引号里），
// 出现竖线的概率极低（真出现了这一条日志的偏移就退化成 0，不会出错）。
//
// 路径统一成正斜杠 —— 远端脚本拼出来的绝对路径也是正斜杠，
// 两边不一致就查不到偏移量（等于这个文件被当成"全新文件"）。
func (s LogSnapshot) shell() string {
	files := s.norm()
	if len(files) == 0 {
		return ""
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		b.WriteString(p)
		b.WriteString("|")
		b.WriteString(strconv.FormatInt(files[p], 10))
		b.WriteString("\n")
	}
	return b.String()
}

// sizeOf 返回某个文件在快照时的大小；不在快照里就是 0（本次新建的文件）。
func (s LogSnapshot) sizeOf(file string) int64 {
	return s.norm()[strings.ReplaceAll(file, "\\", "/")]
}

// norm 把快照的键统一成正斜杠。
//
// 远端脚本拼出来的绝对路径也是正斜杠，两边不一致就查不到偏移量
// （等于这个文件被当成"全新文件"，整份都会贴出来）。
func (s LogSnapshot) norm() map[string]int64 {
	if s.Files == nil {
		return nil
	}
	out := make(map[string]int64, len(s.Files))
	for p, n := range s.Files {
		out[strings.ReplaceAll(p, "\\", "/")] = n
	}
	return out
}
