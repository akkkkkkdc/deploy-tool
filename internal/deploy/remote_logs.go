package deploy

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"deploytool/internal/sshx"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// 远端日志的常见位置。
//
// 用户那边的真实结构是：
//
//	<部署目录>/
//	  logs/
//	    bak/
//	    industry-debug.log
//	    industry-error.log
//	    industry-success.log
//	  application.pid
//	  deploy.txt
//
// 所以日志目录名不固定（logs / log），有的甚至直接放在部署目录下 ——
// 下面几个候选都扫一遍，扫不到再说。
var remoteLogDirs = []string{"logs", "log"}

// remoteLogMaxDepth 日志目录往下最多扫几层。
//
// 用户的 logs/ 下面还有一层 bak/（历史归档），要能看到；
// 再深就多半是别的东西了，不扫。
const remoteLogMaxDepth = 2

// remoteLogTailBytes 读日志尾部时最多取多少字节。
//
// 200 KB 大概是一两千行日志，够看现场了；又不会把整份几十 MB 的日志传回来。
const remoteLogTailBytes = 200 * 1024

// remoteLogMaxLines 右侧最多展示多少行。
//
// 用户 12-07 明确要求：选中日志后右侧**只显示最后 200 行**。
//
// 原因：一份日志几万行是常事，全塞进界面滚动条拉到底也找不到刚才那条，
// 而且 DOM 节点多起来界面会发涩。出事时人在看的本来就是最后那几行。
const remoteLogMaxLines = 200

// remoteLogAnchorMaxLines 尾部窗口里没有时间戳时，最多往回多带多少行去找。
//
// 用户 12-10 的要求：最后 200 行里一个时间点都没有的话，
// 界面上得能定位 —— 所以要往回多带一些，直到带上最近的一个带时间戳的行。
//
// 但不能无限往回带：一份日志几万行是常事，全部塞进界面会卡死。
// 所以有上限；超了就走「折叠」那条路（见 tailLinesWithAnchor）。
const remoteLogAnchorMaxLines = 2000

// RemoteLogFile 远端的一个日志文件。
type RemoteLogFile struct {
	// Path 相对部署目录的路径，例如 logs/industry-error.log。
	Path string `json:"path"`
	// Name 文件名。
	Name string `json:"name"`
	// Size 字节数。
	Size int64 `json:"size"`
	// ModUnix 修改时间（epoch 秒，0 = 未知）。
	ModUnix int64 `json:"modUnix"`
	// Kind 文件性质：error / success / debug / log。
	Kind string `json:"kind"`
	// Archived 是不是归档 / 历史文件。
	//
	// 归档 = 放在 bak/ 这类归档目录里，或者文件名带日期后缀
	//（industry-error-2026-12-05.log 这种按天滚动的历史文件）。
	// 界面默认不显示这些 —— 用户要的是「当前正在写的那几份」。
	Archived bool `json:"archived"`
}

// RemoteLogContent 读到的日志内容。
type RemoteLogContent struct {
	// Path 相对部署目录的路径。
	Path string `json:"path"`
	// Content 文本内容（已按远端编码解码）。
	Content string `json:"content"`
	// TotalSize 文件总字节数。
	TotalSize int64 `json:"totalSize"`
	// Truncated 是否只取了尾部。
	Truncated bool `json:"truncated"`
	// Encoding 远端文件的编码：utf-8 / gbk / unknown。
	Encoding string `json:"encoding"`
	// Lines 返回了多少行（已经被行数上限裁过）。
	Lines int `json:"lines"`
	// LineTruncated 行数有没有被上限裁掉（true = 界面只显示了最后几行）。
	LineTruncated bool `json:"lineTruncated"`
	// MaxLines 尾部窗口的行数（常规 200；为了带上时间点可能变多）。
	// 界面用它提示「只显示最后 N 行」。
	MaxLines int `json:"maxLines"`
	// AnchorTS 保底的那个时间点（最近一个带时间戳的行）。
	//
	// 用户 12-10 要求：只显示最后 200 行没问题，但这 200 行里一个时间戳都没有时，
	// 界面上得能定位 —— 所以程序会往回多带一些行，至少带出一个时间点。
	// 空 = 这份日志从头到尾都没有时间戳。
	AnchorTS string `json:"anchorTS"`
	// AnchorSkipped 锚点和尾部窗口之间折叠了多少行（0 = 没折叠）。
	AnchorSkipped int `json:"anchorSkipped"`
	// Entries 带时间戳的那些行 —— 界面靠它做「按时间跳转」。
	Entries []RemoteLogEntry `json:"entries"`
}

// RemoteLogEntry 日志里带时间戳的一行。
//
// 有了它界面才能按时间找日志：列出所有时间点、上一条 / 下一条、
// 直接跳到某个时刻。
type RemoteLogEntry struct {
	// Line 行号（0 起，对应 Content 里的行）。
	Line int `json:"line"`
	// TS 时间文本，原样保留（如 "2026-12-07 10:00:01"）。
	TS string `json:"ts"`
	// Ms epoch 毫秒（本地时区）。
	// 只有时分秒的行用推断出来的日期补齐。
	Ms int64 `json:"ms"`
}

// RemoteProcessStatus 远端应用进程的状态。
type RemoteProcessStatus struct {
	// PIDFile 找到的 pid 文件（相对部署目录）。
	PIDFile string `json:"pidFile"`
	// PID 进程号（0 = 没读到）。
	PID int `json:"pid"`
	// Alive 进程还在不在。
	Alive bool `json:"alive"`
	// Note 补充说明（比如 pid 文件读到了但进程已经没了）。
	Note string `json:"note"`
	// Source 凭什么这么判断的："pid 文件" / "进程扫描" / ""（没判断出来）。
	Source string `json:"source"`
	// Ports 进程正在监听的端口（扫进程时才有）。
	Ports []int `json:"ports"`
}

// ListRemoteLogFiles 列出远端部署目录下的日志文件。
//
// 扫两处：部署目录本身（有的项目把日志直接放那儿），
// 以及部署目录下的 logs/ 与 log/（含它们的下一层，比如 logs/bak/）。
//
// 全部走 SFTP，不在远端起 find/ls 进程 —— 不用跟各家的命令输出格式较劲，
// 也不用担心路径里的特殊字符。
func ListRemoteLogFiles(conn *sshx.Conn, dir string) ([]RemoteLogFile, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("未配置远端部署目录")
	}

	seen := map[string]bool{}
	// 空切片而不是 nil —— nil 序列化成 JSON 的 null，
	// 前端 list.sort / files.length 会直接抛异常。
	out := []RemoteLogFile{}

	add := func(rel string, e sshx.RemoteEntry, archived bool) {
		if e.IsDir || !isLogFile(e.Name) {
			return
		}
		if seen[rel] {
			return
		}
		seen[rel] = true
		out = append(out, RemoteLogFile{
			Path:     rel,
			Name:     e.Name,
			Size:     e.Size,
			ModUnix:  e.ModTime.Unix(),
			Kind:     logKind(e.Name),
			Archived: archived || isRotatedLog(e.Name),
		})
	}

	// 部署目录本身
	entries, err := conn.ListDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		add(e.Name, e, false)
	}

	// logs/ 与 log/
	for _, sub := range remoteLogDirs {
		base := sshx.JoinRemote(dir, sub)
		entries, err := conn.ListDir(base)
		if err != nil {
			continue // 这个目录不存在，跳过
		}
		for _, e := range entries {
			if !e.IsDir {
				add(sub+"/"+e.Name, e, false)
				continue
			}
			// 再往下一层（比如 logs/bak/）
			if remoteLogMaxDepth < 2 {
				continue
			}
			// bak/ 这类归档目录里的东西是历史 —— 标成归档，
			// 界面默认不列（要看得手动打开「显示归档」）。
			arch := isArchiveDir(e.Name)
			sub2, err2 := conn.ListDir(sshx.JoinRemote(base, e.Name))
			if err2 != nil {
				continue
			}
			for _, e2 := range sub2 {
				add(sub+"/"+e.Name+"/"+e2.Name, e2, arch)
			}
		}
	}

	// 新的在前；同样新的按名字排，顺序稳定。
	sortRemoteLogs(out)
	return out, nil
}

// sortRemoteLogs 按修改时间倒序排（新的在前），时间相同按名字排。
func sortRemoteLogs(files []RemoteLogFile) {
	// 简单插入排序：文件数量很少（几十个），不值得引 sort 的复杂比较。
	for i := 1; i < len(files); i++ {
		for j := i; j > 0; j-- {
			a, b := files[j-1], files[j]
			if a.ModUnix > b.ModUnix || (a.ModUnix == b.ModUnix && a.Path <= b.Path) {
				break
			}
			files[j-1], files[j] = b, a
		}
	}
}

// isLogFile 这个文件算不算日志。
func isLogFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, ".log")
}

// remoteLogArchiveDirs 归档目录名（小写比较）。
//
// 用户那边的 logs/ 下面有个 bak/，里面堆的是按天滚动的历史日志。
// 那些是历史，不是「当前正在写的那份」，默认不列。
var remoteLogArchiveDirs = map[string]bool{
	"bak": true, "backup": true, "backups": true,
	"archive": true, "archives": true, "archived": true,
	"history": true, "hist": true, "old": true,
	"rotate": true, "rotated": true,
}

// isArchiveDir 这个子目录是不是归档目录。
func isArchiveDir(name string) bool {
	return remoteLogArchiveDirs[strings.ToLower(strings.TrimSpace(name))]
}

// rotatedLogRe 匹配「按日期滚动的历史日志」名里的日期部分（结尾）。
//
//	2026-12-05      按天归档（logback 那套）
//	20261205        同上，日期不带横杠
//	2026-12-05-10   按小时归档（末尾那个 10 是小时）
var rotatedLogRe = regexp.MustCompile(`(\d{4}-\d{2}-\d{2})([-.]\d{1,2})?$|(\d{8})([-.]\d{1,2})?$`)

// isRotatedLog 这个文件名是不是「按日期滚动的历史日志」。
//
// 用户那边的 logs/ 里除了当前正在写的 industry-error.log，
// 还有一串 industry-error-2026-12-05.log、industry-error-2026-12-04.log ——
// 按天归档下来的历史。那是历史，不是「当前」：
//
//	industry-error-2026-12-05.log   按天归档（logback 那套）
//	industry-error-20261205.log     同上，日期不带横杠
//	industry-error.log.20241201     归档时改名（把原名后面加日期）
//	industry-error-2026-12-05.log.gz  压缩过的归档
func isRotatedLog(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}

	// 形式一：日期在整个文件名的**结尾** —— industry-error.log.20241201
	if m := rotatedLogRe.FindStringSubmatch(lower); m != nil && looksLikeDate(rotatedDate(m)) {
		return true
	}

	// 形式二：日期在扩展名**前面** —— industry-error-2026-12-05.log
	//（也可能是 .log.gz 这种压缩过的）
	stem := stripLogExts(lower)
	if m := rotatedLogRe.FindStringSubmatch(stem); m != nil && looksLikeDate(rotatedDate(m)) {
		return true
	}
	return false
}

// rotatedLogExts 归档日志可能带的外层扩展名。
//
// 只认这些 —— 砍掉别的扩展名（比如 .weekly）会把日期「挪」到结尾，
// 明明是当前日志的文件就被误判成历史了。
var rotatedLogExts = map[string]bool{
	"log": true, "txt": true, "out": true,
	"gz": true, "zip": true, "bz2": true, "xz": true, "zst": true,
}

// stripLogExts 砍掉结尾最多两层「日志类」扩展名。
func stripLogExts(stem string) string {
	for i := 0; i < 2; i++ {
		j := strings.LastIndex(stem, ".")
		if j <= 0 {
			break
		}
		if !rotatedLogExts[strings.ToLower(stem[j+1:])] {
			break
		}
		stem = stem[:j]
	}
	return stem
}

// rotatedDate 从 rotatedLogRe 的匹配结果里取出日期那部分。
func rotatedDate(m []string) string {
	if m[1] != "" {
		return m[1]
	}
	return m[3]
}

// looksLikeDate 这段文本是不是日期（2026-12-05 或 20261205）。
func looksLikeDate(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) == 8 && allDigits(s) {
		s = s[:4] + "-" + s[4:6] + "-" + s[6:]
	}
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	if !allDigits(s[:4]) || !allDigits(s[5:7]) || !allDigits(s[8:10]) {
		return false
	}
	m, _ := strconv.Atoi(s[5:7])
	d, _ := strconv.Atoi(s[8:10])
	return m >= 1 && m <= 12 && d >= 1 && d <= 31
}

// allDigits 这段文本是不是全是数字。
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// logKind 从文件名判断日志性质：error / success / debug / log。
func logKind(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "error"), strings.Contains(lower, "fail"), strings.Contains(lower, "exception"):
		return "error"
	case strings.Contains(lower, "success"):
		return "success"
	case strings.Contains(lower, "debug"):
		return "debug"
	default:
		return "log"
	}
}

// ReadRemoteLogTail 读远端日志的尾部。
//
// relPath 是相对部署目录的路径（必须先过 ValidateRemoteRelPath）。
func ReadRemoteLogTail(conn *sshx.Conn, dir, relPath string, maxBytes int64) (RemoteLogContent, error) {
	if err := ValidateRemoteRelPath(relPath); err != nil {
		return RemoteLogContent{}, err
	}
	full := sshx.JoinRemote(dir, relPath)
	if full == "" {
		return RemoteLogContent{}, fmt.Errorf("日志路径为空")
	}

	data, total, cutHead, err := conn.ReadFileTail(full, maxBytes)
	if err != nil {
		return RemoteLogContent{}, err
	}
	text, enc, _ := decodeRemoteText(data, cutHead)
	win := tailLinesWithAnchor(text)
	return RemoteLogContent{
		Path:          relPath,
		Content:       win.text,
		TotalSize:     total,
		Truncated:     int64(len(data)) < total,
		Encoding:      enc,
		Lines:         win.lines,
		LineTruncated: win.truncated,
		MaxLines:      win.tailLines,
		AnchorTS:      win.anchorTS,
		AnchorSkipped: win.skipped,
		Entries:       parseLogEntries(win.text),
	}, nil
}

// logTSRe 匹配行首的时间戳。
//
//	2026-12-07 10:00:01          常见格式
//	2026-12-07T10:00:01.123      ISO
//	2026-12-07 10:00:01,123      logback 默认（逗号毫秒）
//	[2026-12-07 10:00:01]        带方括号
//	10:00:01                     只有时分秒（日期靠上下文推断）
var logTSRe = regexp.MustCompile(`^\[?\s*(?:(\d{4})-(\d{2})-(\d{2})[ T])?(\d{1,2}):(\d{2}):(\d{2})([.,]\d{1,3})?`)

// parseLogEntries 从日志文本里找出带时间戳的行。
//
// 日志里时间戳不一定带日期（只有 10:00:01），这种用「最近一条带日期的」
// 的日期补上；一条带日期的都没有，就用文件里第一条带日期的补。
func parseLogEntries(text string) []RemoteLogEntry {
	lines := strings.Split(text, "\n")

	type raw struct {
		line    int
		ts      string
		hasDate bool
		date    [3]int // 年 月 日
		clock   [4]int // 时 分 秒 毫秒
	}
	var raws []raw
	var firstDate [3]int
	haveFirstDate := false

	for i, line := range lines {
		m := logTSRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		r := raw{line: i}
		// 时间文本从第一个数字开始（前面可能有 "[" 和空格）。
		r.ts = tsText(m[0])
		if m[1] != "" {
			r.hasDate = true
			r.date = [3]int{atoiOrZero(m[1]), atoiOrZero(m[2]), atoiOrZero(m[3])}
			if !haveFirstDate {
				firstDate = r.date
				haveFirstDate = true
			}
		}
		r.clock = [4]int{atoiOrZero(m[4]), atoiOrZero(m[5]), atoiOrZero(m[6]), millisOf(m[7])}
		raws = append(raws, r)
	}

	out := make([]RemoteLogEntry, 0, len(raws))
	var curDate [3]int
	curOK := false
	for _, r := range raws {
		date := curDate
		if r.hasDate {
			date = r.date
			curDate = r.date
			curOK = true
		} else if !curOK {
			date = firstDate
		}
		t := time.Date(date[0], time.Month(date[1]), date[2],
			r.clock[0], r.clock[1], r.clock[2], r.clock[3]*int(time.Millisecond), time.Local)
		out = append(out, RemoteLogEntry{Line: r.line, TS: r.ts, Ms: t.UnixMilli()})
	}
	return out
}

// isDigitRune 判断是不是数字字符。
func isDigitRune(r rune) bool { return r >= '0' && r <= '9' }

// atoiOrZero 解析数字，失败返回 0。
func atoiOrZero(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// millisOf 解析 ",123" / ".123" 里的毫秒。
//
// 不足三位按补零算（Java 的 SSS 会补齐成三位）。
func millisOf(s string) int {
	if len(s) < 2 {
		return 0
	}
	digits := s[1:]
	for len(digits) < 3 {
		digits += "0"
	}
	return atoiOrZero(digits[:3])
}

// logWindow 远端日志窗口 —— 界面右侧最终显示的那一段。
type logWindow struct {
	// text 展示的文本。
	text string
	// lines 展示的行数（含锚点行和折叠标记行）。
	lines int
	// tailLines 尾部窗口的行数（界面提示「只显示最后 N 行」用）。
	tailLines int
	// truncated 前面有没有被裁掉。
	truncated bool
	// anchorTS 保底的时间点（空 = 整份日志里都没有时间戳）。
	anchorTS string
	// skipped 锚点和尾部窗口之间折叠了多少行（0 = 没折叠）。
	skipped int
}

// tailLinesWithAnchor 只留最后 n 行，但**保底留一个时间点**。
//
// 用户 12-10 的要求：右侧默认只显示最后 200 行没问题，
// 但这 200 行里如果连一个时间戳都没有，就得往回多带一些 ——
// 界面上至少要能看到一个「2026-12-10 10:10:22.476 xxx」这样的时间点，
// 否则完全不知道现在看的是哪一段。
//
// 三种结果：
//  1. 最后 200 行里本来就有时间戳 —— 照旧只留 200 行（老行为）。
//  2. 往回扩（最多 remoteLogAnchorMaxLines 行）找到了 —— 窗口直接扩到那一行。
//  3. 更远处才有 —— 把那个时间点提到最前面，中间用一行标记隔开。
//
// 判定「有没有时间戳」用的是 logTSRe —— 跟界面「按时间跳转」是同一套规则。
func tailLinesWithAnchor(text string) logWindow {
	all := strings.Split(text, "\n")
	// 末尾的空行（文件以 \n 结尾时 split 出来的）不算一行
	if len(all) > 0 && all[len(all)-1] == "" {
		all = all[:len(all)-1]
	}
	if len(all) <= remoteLogMaxLines {
		// 没超上限：全文都在，但锚点照样要报（界面靠它显示「最近时间点」）。
		_, ts := lastTSIn(all, 0, len(all))
		return logWindow{text: text, lines: len(all), tailLines: len(all), anchorTS: ts}
	}
	base := len(all) - remoteLogMaxLines

	// 1) 尾部窗口里本来就有时间戳 —— 只留最后 200 行。
	if _, ts := lastTSIn(all, base, len(all)); ts != "" {
		return logWindow{
			text:      joinLogLines(all[base:], text),
			lines:     len(all) - base,
			tailLines: len(all) - base,
			truncated: true,
			anchorTS:  ts,
		}
	}

	// 2) 往回扩，最多 remoteLogAnchorMaxLines 行。
	limit := base - remoteLogAnchorMaxLines
	if limit < 0 {
		limit = 0
	}
	if at, ts := lastTSIn(all, limit, base); at >= 0 {
		return logWindow{
			text:      joinLogLines(all[at:], text),
			lines:     len(all) - at,
			tailLines: len(all) - at,
			truncated: true,
			anchorTS:  ts,
		}
	}

	// 3) 附近没有 —— 在整份文件里找最近的一个时间点，提到最前面。
	far, ts := lastTSIn(all, 0, len(all))
	if far < 0 {
		// 整份日志都没有时间戳 —— 那就没办法了，只能这样。
		return logWindow{
			text:      joinLogLines(all[base:], text),
			lines:     len(all) - base,
			tailLines: len(all) - base,
			truncated: true,
		}
	}
	skipped := base - far - 1
	head := []string{all[far], fmt.Sprintf("…… 中间折叠了 %d 行 ……", skipped)}
	parts := append(head, all[base:]...)
	return logWindow{
		text:      joinLogLines(parts, text),
		lines:     len(parts),
		tailLines: len(all) - base,
		truncated: true,
		anchorTS:  ts,
		skipped:   skipped,
	}
}

// joinLogLines 拼行，并保留文件末尾的换行（跟原来的行为一致）。
func joinLogLines(lines []string, text string) string {
	out := strings.Join(lines, "\n")
	if strings.HasSuffix(text, "\n") {
		out += "\n"
	}
	return out
}

// lastTSIn 在 [from, to) 这一段里从后往前找最近的一个带时间戳的行。
//
// 返回行号和时间文本；找不到返回 -1 和空串。
func lastTSIn(all []string, from, to int) (int, string) {
	for i := to - 1; i >= from; i-- {
		if ts, ok := logTSOf(all[i]); ok {
			return i, ts
		}
	}
	return -1, ""
}

// logTSOf 取出这一行开头的时间文本（没有时间戳就返回 false）。
//
// 和界面「按时间跳转」用的是同一套判定（logTSRe）。
func logTSOf(line string) (string, bool) {
	m := logTSRe.FindStringSubmatch(line)
	if m == nil {
		return "", false
	}
	return tsText(m[0]), true
}

// tsText 从匹配到的片段里取出时间文本（前面可能有 "[" 和空格）。
func tsText(matched string) string {
	if p := strings.IndexFunc(matched, isDigitRune); p >= 0 {
		return matched[p:]
	}
	return matched
}

// ValidateRemoteRelPath 检查相对路径是否合法。
//
// 路径会拼进远端地址，挡掉「../」穿越和引号等特殊字符。
func ValidateRemoteRelPath(relPath string) error {
	p := strings.TrimSpace(relPath)
	if p == "" {
		return fmt.Errorf("日志路径为空")
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return fmt.Errorf("日志路径必须是相对路径：%s", relPath)
	}
	if strings.Contains(p, "..") {
		return fmt.Errorf("日志路径不合法：%s", relPath)
	}
	if strings.ContainsAny(p, "\"'`$;&|<>()\n\r\t*?[]{}!") {
		return fmt.Errorf("日志路径含非法字符：%s", relPath)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." {
			return fmt.Errorf("日志路径不合法：%s", relPath)
		}
	}
	return nil
}

// decodeRemoteText 把远端字节解码成文本。
//
// 远端日志的编码不一定：Linux 上的 Java 服务多半是 UTF-8，
// 但也有 GBK 的。UTF-8 校验不过就按 GBK 解一次，总比显示乱码强。
//
// cutHead 表示数据是从文件中间截出来的（只取了尾部）——
// 这时第一行可能是被切断的半个字符，先丢掉再判编码。
func decodeRemoteText(data []byte, cutHead bool) (string, string, int) {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	if cutHead {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		} else {
			s = ""
		}
	}
	// 去掉尾部可能残留的半个多字节字符（只在整体本来就是 UTF-8 时才动）。
	s = trimPartialUTF8(s)
	lines := 0
	if s != "" {
		lines = strings.Count(s, "\n")
		if !strings.HasSuffix(s, "\n") {
			lines++
		}
	}
	if utf8.ValidString(s) {
		return s, "utf-8", lines
	}
	dec := simplifiedchinese.GBK.NewDecoder()
	if out, err := dec.String(s); err == nil {
		return out, "gbk", lines
	}
	return s, "unknown", lines
}

// trimPartialUTF8 去掉尾部被切断的半个多字节字符。
//
// 截断日志（只取尾部 N 字节）经常停在多字节字符中间，比如 UTF-8 的「这」
// 是 E8 BF 99，切断了只剩 E8 BF。这时整段其实仍是 UTF-8，只是最后那个字符
// 残缺 —— 不处理的话会因为「非法 UTF-8」被整体按 GBK 解，满屏乱码。
//
// 两个条件都要满足才裁：
//   1. 被裁掉的那几个字节**看起来**是一个被切断的多字节字符
//      （合法起始字节 + 合法后续字节，且长度不够凑齐）；
//   2. 裁完之后整段能合法解码。
//
// 第 1 条不能省 —— GBK 日志里「中文」是两个字节 D6 D0，
// D0 单独拿出来也像个 UTF-8 起始字节。只看第 2 条的话，
// 一份「abc中」这样的 GBK 日志会被裁掉尾巴，还被误标成 utf-8。
func trimPartialUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	for k := 1; k <= 3 && k <= len(s); k++ {
		if !looksLikePartialUTF8(s[len(s)-k:]) {
			continue
		}
		candidate := s[:len(s)-k]
		if utf8.ValidString(candidate) {
			return candidate
		}
	}
	return s
}

// looksLikePartialUTF8 这几个字节像是一个被切断的多字节字符。
func looksLikePartialUTF8(tail string) bool {
	if len(tail) == 0 {
		return false
	}
	b0 := tail[0]
	var need int
	switch {
	case b0 >= 0xC2 && b0 <= 0xDF:
		need = 2
	case b0 >= 0xE0 && b0 <= 0xEF:
		need = 3
	case b0 >= 0xF0 && b0 <= 0xF4:
		need = 4
	default:
		return false // 不是合法的多字节起始字节
	}
	if len(tail) >= need {
		return false // 长度够，不是残缺的
	}
	for i := 1; i < len(tail); i++ {
		if tail[i] < 0x80 || tail[i] > 0xBF {
			return false // 后续字节不合法，不是一个被切断的字符
		}
	}
	return true
}

// remoteLogPathJoin 拼远端日志的完整路径（给下载用）。
func remoteLogPathJoin(dir, relPath string) string {
	return path.Join(strings.TrimSpace(dir), strings.TrimSpace(relPath))
}

// DownloadRemoteLogTo 把远端日志下载到本地文件。
//
// 校验和拼路径都收在这一处 —— 界面层（app.go）先问用户「存到哪」，
// 再调这个函数。这样「路径穿越」这道闸不必依赖调用方记得调：
// 上层只管给一个本地路径，合法性由这里兜住。
//
// 下载是逐字节复制，不做解码：服务器上那份日志是什么编码，存下来就是什么编码。
func DownloadRemoteLogTo(conn *sshx.Conn, dir, relPath, localPath string) error {
	if err := ValidateRemoteRelPath(relPath); err != nil {
		return err
	}
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("未配置远端部署目录")
	}
	if strings.TrimSpace(localPath) == "" {
		return fmt.Errorf("未选择本地保存路径")
	}
	return conn.DownloadFile(remoteLogPathJoin(dir, relPath), localPath)
}
