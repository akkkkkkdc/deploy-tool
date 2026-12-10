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
	// DefaultProbeBudget 探活的总时间预算（默认 3 分钟）。
	//
	// **按时间算，不按次数算。** 原因很实际：有的 Spring Boot 项目启动要 2 分钟，
	// 固定「N 次 × 固定间隔」两头不讨好 ——
	//   - 间隔短、次数少 → 慢项目还没起来就被判失败；
	//   - 为了照顾慢项目把间隔拉长 → 快项目明明 5 秒就起来了，用户白等 30 秒才发现。
	// 改成时间预算 + 递增间隔后，两种都照顾得到（见 probeIntervalAt）。
	// 个别启动特别慢的应用可以在应用配置里单独调大（ProbeTimeoutSec）。
	DefaultProbeBudget = 180 * time.Second

	// probeMaxInterval 递增间隔的上限。
	//
	// 封顶 20 秒：预算内最后一轮探活与真实就绪时刻最多差一个间隔，
	// 20 秒是「响应及时」与「别把远端刷太狠」之间比较舒服的平衡点。
	probeMaxInterval = 20 * time.Second

	// probeLogShow 失败时每个日志文件最多展示多少行。
	probeLogShow = 80
	// probeLogScan 一次抓多少行日志用于判定（比展示的多）。
	probeLogScan = 300
	// probeLogMaxBytes 单个日志文件最多取多少字节的新增内容。
	//
	// 上限是为了防止一次传输把 SSH 通道塞满：
	// 日志可能是几 MB 的二进制/超长行，取尾部一段就够了。
	probeLogMaxBytes = 128 * 1024
	// probeCurlTimeout 探端口时 curl 的超时（秒）。
	//
	// 端口没监听时连接会被立即拒绝（毫秒级），这个超时只在
	// 「端口已经 LISTEN 但应用还没响应」时才会等满 —— 而那正是
	// 探活早期最常见的状态，所以要压短。
	probeCurlTimeout = 2
)

// ProbeOptions 一次探活的配置。
type ProbeOptions struct {
	// Dir 远端部署目录（进程与日志的查找位置）。
	Dir string
	// JarName 用于在远端匹配 java 进程。
	JarName string
	// URL 健康检查地址（可选）。配了就多一路判定，能确认应用真的可用了。
	URL string
	// LogFile 用户显式指定的日志文件（可选）。支持绝对路径，或相对 Dir 的相对路径。
	//
	// 界面上已经不给入口了（v2.9.1 剔除），但老配置里可能还留着值 ——
	// 留着就当"额外的候选文件"一起读，不影响自动扫描。
	LogFile string
	// LogSnap 部署启动**之前**抓的远端日志快照。
	//
	// 用途：只读本次启动新写出来的内容。
	// 用户自己的脚本如果用 >> 追加日志，上一轮的 "Started X in 12 seconds"
	// 还留在文件里 —— 不做偏移就会把旧内容当成本次启动成功的证据。
	//
	// 快照同时记录了当时的时间和每个候选文件的大小，
	// 所以能分清「这次新写出来的」和「上一轮遗留的」。
	LogSnap LogSnapshot
	// Port 服务端口（可选）。用户填了就优先用它判定就绪。
	Port int
	// BaselinePIDs 部署启动**之前**就已经在跑、命令行里带着同一个 jar 的进程号。
	//
	// 用途：把「这次部署新起的进程」和「上次部署留下的旧进程」分开。
	// 旧进程还占着端口时，不能拿它的端口当成本次启动成功的证据 ——
	// 那正是「提示成功、其实项目根本没起来」的成因。
	//
	// 空（没抓到基线）时判定会放宽：端口在监听就算就绪。
	BaselinePIDs []int
	// SettleWindow 「端口在监听」之后的稳定观察期（秒）。
	//
	// 0 = 用默认值（30 秒）；负数 = 关掉观察期（不推荐）。
	//
	// 端口开了不代表应用起来了 —— 应用可能绑上端口之后又崩掉
	// （真机案例：绑上端口 23 秒后因为 Bean 循环依赖退出）。
	// 观察期内进程退出就算这次启动失败。
	SettleWindow int
	// Budget 探活的总时间预算，默认 DefaultProbeBudget（180 秒）。
	//
	// 传 0 或负数表示用默认值。个别启动特别慢的应用可以在配置里单独调大。
	Budget time.Duration
	// Log 输出探活过程。
	Log Logger
}

// probeIntervalAt 第 n 轮（n 从 1 开始）之前该等多久。
//
// **前密后疏**：第 1 轮立刻探，之后 2s → 3s → 5s → 8s → 12s，之后一律 20s。
//
// 为什么不是固定间隔：
//   - 启动快的应用（十来秒）能被 2~5 秒的密集轮询很快抓到，不用白等一整个间隔；
//   - 启动慢的应用（2 分钟）后面 20 秒一轮照样等得到，不会漏；
//   - 远端负载也低 —— 180 秒预算内总共探十几轮，比原来「5 轮 × 30 秒」多不了几次，
//     而单轮探活已经优化到只剩 72 次 fork。
func probeIntervalAt(n int) time.Duration {
	switch n {
	case 0:
		return 0
	case 1:
		return 2 * time.Second
	case 2:
		return 3 * time.Second
	case 3:
		return 5 * time.Second
	case 4:
		return 8 * time.Second
	case 5:
		return 12 * time.Second
	default:
		return probeMaxInterval
	}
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
	// LogTail 本次启动新写出来的日志内容（所有文件拼在一起），失败时打出来给用户看。
	LogTail []string
	// Logs 本次启动新写出来的日志，按文件分开。
	//
	// 失败时按文件展示更清楚：用户能一眼看出是哪个日志出的问题。
	Logs []ProbeLogFile
	// LogFile 上面那段内容出自哪个日志文件（空 = 没找到可读的日志）。
	LogFile string
	// LogStartupText 从日志里读到的启动耗时描述。
	// Spring Boot 会打印 "Started Xxx in 12.345 seconds"，这是最精确的启动耗时。
	LogStartupText string
}

// ProbeLogFile 一个日志文件里**本次新增**的内容。
type ProbeLogFile struct {
	// File 日志文件的绝对路径。
	File string
	// Lines 本次新增的日志行。
	Lines []string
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

// fatalHints 出现即可断定「这次启动没戏了」，不必再等预算耗尽。
//
// **刻意比 failureHints 严。** 多出来的 "Caused by:" 排除在外：
// 它只是异常堆栈里的一行，被 catch 住打日志的非致命异常也会出现
// （Spring 里很常见），拿它提前判失败会误伤那些其实能起来的应用。
var fatalHints = []string{
	"APPLICATION FAILED TO START",
	"Error starting ApplicationContext",
	// "Application run failed" 是 Spring Boot 自己打的那行启动失败日志。
	//
	// 为什么单列它：Spring Boot 的 "APPLICATION FAILED TO START" 横幅
	// **不一定进日志文件** —— 应用按 ERROR 级别分流到 industry-error.log 时，
	// 常见的情况是横幅只打在控制台，日志文件里只剩这一行。
	// 只认横幅的话，这种失败会被漏掉，然后端口检查又会被旧进程占着的端口
	// 骗过去，报出一个假的「部署成功」。
	"Application run failed",
	"Exception in thread \"main\"",
	"Address already in use",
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
// 节奏：第一次立刻探，之后按 probeIntervalAt 前密后疏地轮询，
// 直到 Budget（默认 180 秒）用完。用户可以在应用配置里关掉探活。
//
// **不等到预算耗尽的两种情况**（否则明知道失败了还让用户干等）：
//   - 日志里出现 fatalHints 里的确定性失败特征 → 立刻判失败；
//   - 进程出现过、之后连续两轮都找不到 → 立刻判失败。
func Probe(ctx context.Context, conn *sshx.Conn, opt ProbeOptions) ProbeResult {
	logf := func(level, format string, a ...any) {
		if opt.Log != nil {
			opt.Log(level, fmt.Sprintf(format, a...))
		}
	}
	budget := opt.Budget
	if budget <= 0 {
		budget = DefaultProbeBudget
	}

	started := time.Now()
	deadline := started.Add(budget)
	var res ProbeResult

	// baseline 部署启动之前就已经在跑的同名进程（集合形式，方便查）。
	//
	// 它是"本次启动的进程"和"上次留下的旧进程"的分界线。
	baseline := baselineSet(opt.BaselinePIDs)

	// seenPID / missedAfterSeen 用来认「进程起来过又退出了」。
	//
	// 刻意要求**连续两轮**都找不到才判失败：单轮找不到有可能是
	// 进程正在 fork/替换的瞬间，一轮就下结论会误伤。
	seenPID := false
	missedAfterSeen := 0
	// probeErrors 探活命令本身执行失败（SSH 抖动）的次数。
	probeErrors := 0

	for attempt := 1; ; attempt++ {
		if attempt > 1 {
			wait := probeIntervalAt(attempt - 1)
			left := time.Until(deadline)
			if left <= 0 {
				break
			}
			// 剩下的预算不够再等一整轮 —— 等完最后这点时间，再探最后一次。
			if left < wait {
				wait = left
			}
			logf("info", "  应用尚未就绪，%s 后进行第 %d 次探活（已等 %s / 预算 %s）…",
				wait.Round(time.Second), attempt,
				time.Since(started).Round(time.Second), budget)
			select {
			case <-ctx.Done():
				res.Attempts = attempt - 1
				res.Reason = "探活已取消"
				res.StartupMs = time.Since(started).Milliseconds()
				return res
			case <-time.After(wait):
			}
		} else {
			logf("info", "  开始探活（最长等待 %s）…", budget)
		}

		one := probeOnce(ctx, conn, opt)
		res.PID = one.pid
		res.LogTail = one.logTail
		res.Logs = one.logs
		res.LogFile = one.logFile

		// 命令没跑成（SSH 抖了）—— 这次不算数，既不能当成功也不能当失败。
		if !one.ran {
			probeErrors++
			res.Reason = fmt.Sprintf("探活命令执行失败（SSH 连接异常），已发生 %d 次", probeErrors)
			logf("warn", "  第 %d 次探活：命令没能执行成功（SSH 连接可能抖了一下），本次不计入判定", attempt)
			if time.Now().After(deadline) {
				res.Attempts = attempt
				break
			}
			continue
		}
		res.Attempts = attempt

		alive, reason, startupText, source := judge(one, baseline)

		// 日志里明明白白写着启动失败 —— 这时候**不能**判成功。
		//
		// 顺序很重要：以前是"先判成功、成功就返回"，失败特征永远轮不到检查。
		// 于是「端口还在监听（其实是被上次的旧进程占着）+ 日志里写着
		// APPLICATION FAILED TO START」会被判成成功 —— 用户看到的正是这个。
		//
		// 只在**日志快照成功**时才敢这么判：快照失败时探活退化到
		// 「读最近 600 秒内改过的文件」，里面可能混着上一轮的失败信息，
		// 拿它当本次的结论会误报失败。
		if opt.LogSnap.OK {
			if hit := fatalAfterStart(one.logTail); hit != "" {
				res.Reason = "检测到启动失败：" + hit
				res.StartupMs = time.Since(started).Milliseconds()
				logf("err", "  日志里已有明确的失败信息，不再继续等待：%s", hit)
				return res
			}
		}

		if alive {
			// 「端口在监听」不等于「应用真的起来了」。
			//
			// 真机案例：端口开了 23 秒，应用因为 Bean 循环依赖崩掉 ——
			// 端口是通的，应用根本没起来。所以判就绪之后还要再稳一会儿（settle）：
			// 期间进程退出就算这次启动失败。
			//
			// **所有**判定来源都要稳 —— 日志自报「Started」的那条路也不能豁免：
			// 日志快照失败时，探活读到的内容可能混着上一轮残留的
			// 「Started App in 57.5 seconds」，拿它当证据就是拿旧日志糊弄用户。
			{
				readyPort := one.settlePort(baseline)
				watchPID := one.ownerOf(readyPort)
				if watchPID <= 0 {
					watchPID = one.freshPID(baseline)
				}
				if watchPID <= 0 {
					watchPID = one.pid
				}
				if ok, sreason, stext := settleWatch(ctx, conn, opt, watchPID, readyPort); !ok {
					res.Alive = false
					res.Reason = sreason
					res.StartupMs = time.Since(started).Milliseconds()
					res.PID = watchPID
					logf("err", "  %s", sreason)
					return res
				} else if stext != "" {
					startupText = stext
					source = "log"
				}
			}
			res.Alive = true
			res.StartupMs = time.Since(started).Milliseconds()
			res.Reason = reason
			res.Source = source
			res.LogStartupText = startupText
			res.Port = one.readyPort()
			logf("ok", "  探活通过（第 %d 次，等了 %s）：%s",
				attempt, time.Since(started).Round(time.Millisecond), reason)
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
		if fresh := one.freshPID(baseline); fresh > 0 {
			logf("info", "  应用进程已启动 (PID %d)，%s", fresh, one.waitingFor())
		} else if one.oldAlive(baseline) {
			logf("info", "  只找到部署前就存在的旧进程 (PID %d)，本次启动的进程还没出现", one.pid)
		} else {
			logf("info", "  第 %d 次探活未通过：%s", attempt, reason)
		}

		// ── 不等到预算耗尽的情况 ──────────────────────────────────────────

		// ① 日志里写明启动失败的情况，已经在判成功之前查过了
		//    （fatalAfterStart）—— 到这里说明日志里没有失败信息。

		// ② 进程出现过、之后连续两轮都找不到 —— 多半是启动时崩了。
		//
		// 只有命令**真的跑成了**（one.ran）才算一次「找不到」；
		// SSH 抖掉的那几轮在上面的分支里已经 continue 掉了，不会走到这里。
		//
		// 「出现过」指的是**本次部署新起的**那个进程 —— 部署前就在跑的旧进程
		// 不算数，否则旧进程一直在那儿就会把"新进程压根没起来"这件事盖住。
		if one.freshPID(baseline) > 0 {
			seenPID = true
			missedAfterSeen = 0
		} else if seenPID {
			missedAfterSeen++
			if missedAfterSeen >= 2 {
				res.Reason = "应用进程启动后又退出了（连续 2 次探活都找不到它）"
				res.StartupMs = time.Since(started).Milliseconds()
				logf("err", "  %s，不再继续等待", res.Reason)
				return res
			}
		}

		// ③ 只是可疑、断定不了失败 —— 提示一下，继续等。
		if hit := findFailureHint(one.logTail); hit != "" {
			res.Reason = "检测到启动失败：" + hit
			logf("warn", "  日志里已有可疑的失败信息（尚不能断定，继续等待）：%s", hit)
		}

		if time.Now().After(deadline) {
			break
		}
	}

	res.StartupMs = time.Since(started).Milliseconds()
	// 预算耗尽时把「探活命令压根没跑成」和「应用真的没起来」分开说 ——
	// 前者要用户去查网络/连接，后者要用户去看应用日志，处理方式完全不同。
	if res.Attempts == 0 && probeErrors > 0 {
		res.Reason = fmt.Sprintf("探活命令一次都没执行成功（SSH 连接异常 %d 次）：%s", probeErrors, res.Reason)
	} else if probeErrors > 0 {
		res.Reason = fmt.Sprintf("%s（期间有 %d 次探活因 SSH 连接异常没跑成）", res.Reason, probeErrors)
	}
	return res
}

// judge 对一次探活的结果做判定。
//
// 返回：是否已启动 / 判定依据 / 日志里的启动耗时描述 / 判定来源。
//
// 判定从强到弱：日志关键字 > 健康检查 > 端口监听。
//
// baseline 是「部署启动之前就已经在跑的同名进程」集合 —— 有了它，
// 端口这一层才能分清"占着端口的是本次启动的进程"还是"上次留下的老进程"。
func judge(one probeOnceResult, baseline map[int]bool) (alive bool, reason string, startupText string, source string) {
	// ① 日志里有启动完成关键字 —— 最强，还能顺带给出精确的启动耗时。
	if m := startedRe.FindStringSubmatch(strings.Join(one.logTail, "\n")); m != nil {
		return true, fmt.Sprintf("日志确认启动完成：%s", m[0]), m[0], "log"
	}
	// ② 健康检查 URL 可用。
	//
	// 但**不能只看响应码**：老配置里填了健康检查地址、上一版的老进程还占着
	// 那个端口时，老进程会替新进程应答 2xx —— 照着它报「部署成功」，
	// 新版本其实已经起不来了。这跟端口那一层是同一个洞，必须一起堵。
	if one.http != "" && one.http != "NOCURL" && one.http != "000" && one.http != "-" {
		if code, err := strconv.Atoi(one.http); err == nil && code >= 200 && code < 400 {
			if bad := one.httpStale(baseline); bad != "" {
				return false, bad, "", ""
			}
			return true, fmt.Sprintf("健康检查返回 %d", code), "", "http"
		}
	}
	// ③ 端口在监听 —— 但占用这个端口的必须是**本次启动的应用进程**。
	//
	// 这一层以前只看"这个端口有没有在监听"，根本不问占着它的是谁：
	// 上一版的老进程还占着服务端口时，新版本绑不上这个端口、起来就退，
	// 探活照样看到"端口在监听"然后报成功 —— 用户看到的正是这个。
	//
	// 三种占用者，三种结论：
	//   - 本次启动的应用进程（名字对得上、且不在部署前的基线里）→ 就绪；
	//   - 部署前就存在的同名进程 → 本次启动没成功；
	//   - 别的程序 → 端口被外人占着。
	for _, p := range one.ports {
		if p.Listening && p.Owner > 0 && one.hasPID(p.Owner) && !baseline[p.Owner] {
			return true, fmt.Sprintf("端口 %d 已经开始监听", p.Port), "", "port"
		}
	}
	for _, p := range one.ports {
		if !p.Listening {
			continue
		}
		if p.Owner > 0 && baseline[p.Owner] {
			return false, fmt.Sprintf(
				"端口 %d 已经在监听，但占着它的是部署前就存在的旧进程（PID %d）—— 本次启动的进程没有起来",
				p.Port, p.Owner), "", ""
		}
	}
	for _, p := range one.ports {
		if !p.Listening {
			continue
		}
		if p.Owner > 0 {
			return false, fmt.Sprintf(
				"端口 %d 已经被别的进程占用（PID %d，不是本次启动的应用）", p.Port, p.Owner), "", ""
		}
		// 占用者认不出来（远端没权限看别人的进程占口）。
		if len(baseline) == 0 {
			return true, fmt.Sprintf("端口 %d 已经开始监听（没能确认占用者是谁）", p.Port), "", "port"
		}
		return false, fmt.Sprintf(
			"端口 %d 在监听，但没能确认占着它的是谁（远端没有查看进程占用端口的权限），"+
				"而部署前就有同名进程在跑 —— 不能算本次启动成功", p.Port), "", ""
	}
	return false, one.notReadyReason(baseline), "", ""
}

// hasPID 这个进程号是不是当前认出来的那些同名进程之一。
func (r probeOnceResult) hasPID(pid int) bool {
	for _, p := range r.pids {
		if p == pid {
			return true
		}
	}
	// 没有进程列表时（老格式输出）只能用单个进程号。
	return len(r.pids) == 0 && r.pid == pid
}

// freshPID 挑出"这次部署之后才起来"的进程号（0 = 没找到）。
func (r probeOnceResult) freshPID(baseline map[int]bool) int {
	for _, p := range r.pids {
		if !baseline[p] {
			return p
		}
	}
	// 没有进程列表时（老格式输出）退回单个进程号。
	if len(r.pids) == 0 && r.pid > 0 && !baseline[r.pid] {
		return r.pid
	}
	return 0
}

// oldAlive 部署前就存在的那个同名进程，现在还在跑。
func (r probeOnceResult) oldAlive(baseline map[int]bool) bool {
	for _, p := range r.pids {
		if baseline[p] {
			return true
		}
	}
	// 没有进程列表时（老格式输出）退回单个进程号。
	if len(r.pids) == 0 && r.pid > 0 && baseline[r.pid] {
		return true
	}
	return false
}

// httpStale 判断「健康检查的应答是不是老进程给的」。
//
// 返回空串 = 没有这个问题；返回非空 = 有问题，说明文字。
//
// 只有**有证据**才下结论（应答的是基线里的老进程、或者占着这个端口的
// 根本不是本次启动的应用）。认不出应答的是谁时，只要部署前就有同名进程
// 还活着就不敢凭这个判成功 —— 这跟端口那一层的口径一致。
func (r probeOnceResult) httpStale(baseline map[int]bool) string {
	// 认得出应答的是谁，就按「是谁」下结论；认不出才走下面的兜底。
	attributed := false
	if r.httpPort > 0 {
		for _, p := range r.ports {
			if p.Port != r.httpPort {
				continue
			}
			if p.Owner > 0 {
				attributed = true
				if baseline[p.Owner] {
					return fmt.Sprintf(
						"健康检查有响应，但应答的是部署前就存在的旧进程（PID %d）—— 本次启动的进程没有起来",
						p.Owner)
				}
				if len(r.pids) > 0 && !r.hasPID(p.Owner) {
					return fmt.Sprintf(
						"健康检查有响应，但占着端口 %d 的是别的进程（PID %d），不是本次启动的应用",
						p.Port, p.Owner)
				}
			}
			break
		}
	}
	if attributed {
		// 应答的就是本次启动的进程（或就是它自己），没问题。
		return ""
	}
	// 认不出应答的是谁 —— 部署前就有同名进程还活着时，不能凭这个判成功。
	if r.oldAlive(baseline) {
		return "健康检查有响应，但没能确认应答的是谁，而部署前就有同名进程在跑 —— 不能算本次启动成功"
	}
	return ""
}

// urlPort 从健康检查 URL 里取端口号；取不到返回 0。
func urlPort(raw string) int {
	u := strings.TrimSpace(raw)
	if u == "" {
		return 0
	}
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	if at := strings.LastIndex(u, "@"); at >= 0 {
		u = u[at+1:]
	}
	// IPv6 字面量：[::1]:8080
	if strings.HasPrefix(u, "[") {
		end := strings.Index(u, "]")
		if end < 0 {
			return 0
		}
		rest := u[end+1:]
		if !strings.HasPrefix(rest, ":") {
			return 0
		}
		return validPort(rest[1:])
	}
	if i := strings.LastIndex(u, ":"); i >= 0 {
		return validPort(u[i+1:])
	}
	return 0
}

// validPort 把字符串转成合法端口号；不合法返回 0。
func validPort(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 || n > 65535 {
		return 0
	}
	return n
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
	return findHint(lines, failureHints)
}

// findFatalHint 在日志里找**确定性**的启动失败特征 —— 找到就可以立刻收工。
func findFatalHint(lines []string) string {
	return findHint(lines, fatalHints)
}

// fatalAfterStart 找出**启动完成之后**出现的致命失败特征。
//
// 两种情况：
//   - 日志里没有"Started X in Y seconds"那行 → 任何致命特征都算数；
//   - 有那行 → 只看它**之后**的致命特征。
//
// 为什么要分这么细：应用起来了、之后又崩了（连接池炸了、后台线程死了），
// 这时日志里既有"Started ... in ... seconds"也有报错 —— 这种该报失败，
// 因为进程已经死了。
// 但反过来，先是失败了一次、后来被拉起来并且成功启动完的，不该再报错。
func fatalAfterStart(lines []string) string {
	from := 0
	for i, l := range lines {
		if startedRe.MatchString(l) {
			from = i + 1
			break
		}
	}
	for i := from; i < len(lines); i++ {
		for _, h := range fatalHints {
			if strings.Contains(lines[i], h) {
				return strings.TrimSpace(lines[i])
			}
		}
	}
	return ""
}

// baselineSet 把基线进程号列表变成便于查询的集合。
func baselineSet(pids []int) map[int]bool {
	if len(pids) == 0 {
		return nil
	}
	m := make(map[int]bool, len(pids))
	for _, p := range pids {
		if p > 0 {
			m[p] = true
		}
	}
	return m
}

// findHint 按顺序扫日志行，返回第一条命中任一特征的行（原样）。
func findHint(lines []string, hints []string) string {
	for _, l := range lines {
		for _, h := range hints {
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
	// Owner 占用这个端口的进程号（0 = 拿不到）。
	//
	// 拿不到通常是因为权限：ss -p / netstat -p 只有 root 才看得到别的进程的占口情况。
	// Owner 已知时才能判断"占着这个端口的是不是本次启动的进程"。
	Owner int
}

// probeOnceResult 一次探活拿到的全部信息。
type probeOnceResult struct {
	// pid 应用进程号（0 = 还没出现）。
	pid int
	// pids 所有命令行里带着这个 jar 的进程号。
	//
	// 为什么要一整份而不只是 pid：线上可能同时留着上一版的老进程。
	// 只认一个的话，"认到的那个是老进程"和"认到的那个是新进程"根本分不清 ——
	// 老进程占着端口时，探活会把它的端口当成本次启动成功的证据。
	pids []int
	// ports 候选端口及其状态。
	ports []portState
	// http 健康检查响应码。
	http string
	// httpPort 健康检查打的是哪个端口（0 = 没配 URL 或 URL 里没写端口）。
	//
	// 用来判断「应答的是不是部署前就存在的旧进程」——
	// 老进程还在应答时，2xx 不能算本次启动成功。
	httpPort int
	// logs 本次启动新写出来的日志，按文件分开。
	logs []ProbeLogFile
	// logFile 实际读的日志文件（第一个）。
	logFile string
	// logTail 日志内容（本次启动新写出来的部分，所有文件拼起来）。
	logTail []string
	// ran 这一轮探活命令**有没有真的执行成功**。
	//
	// 必须有它：SSH 命令失败（连接断了 / 通道被重置 / 超时）时拿回的是空输出，
	// 跟「应用真的没起来」在结构上一模一样。不区分的话，连接抖两下
	// 就会被判成「进程启动后又退出了」—— 那是误报，比多等一会儿严重得多。
	ran bool
}

// probeSettleWindow 「端口在监听」之后的稳定观察期（秒）。
//
// 为什么需要它：端口开始监听**不等于**应用起来了。
//
// 真机案例（2026-12-08 15:46，一次跨分支部署）：
// 新实例 15:46:27.372 绑上服务端口，15:46:50.602 因为 Bean 循环依赖崩掉 ——
// 端口开了 23 秒，应用根本没起来。探活看到「端口在监听」就报了成功，
// 而用户看到的正是「提示成功，其实项目根本没起来」。
//
// 观察期内：
//   - 进程退出 / 日志出现致命失败 → 这次启动失败；
//   - 应用自己报「Started X in Y seconds」→ 强证据，立刻收工（Spring Boot 常用）。
const probeSettleWindow = 30 * time.Second

// probeSettleInterval 观察期里多久复查一次。
const probeSettleInterval = 5 * time.Second

// probeExecTimeout 单条探活命令的墙钟超时。
//
// 这条命令只做「看进程、看端口、读日志尾巴」，正常是秒级完成。
// 卡住就说明远端或者网络有问题 —— 挂着不动只会让用户干等。
const probeExecTimeout = 60 * time.Second

// probeOptions 里 SettleWindow 为 0 时用默认值。
func settleWindowOf(opt ProbeOptions) time.Duration {
	if opt.SettleWindow < 0 {
		return 0
	}
	if opt.SettleWindow == 0 {
		return probeSettleWindow
	}
	return time.Duration(opt.SettleWindow) * time.Second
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
	return listeningPortOf(r.ports)
}

// portListening 这个端口现在还在监听吗。
func (r probeOnceResult) portListening(port int) bool {
	for _, p := range r.ports {
		if p.Port == port {
			return p.Listening
		}
	}
	return false
}

// judgedPort 判定时真正用到的那个端口 ——
// 占用者是「本次启动的进程」的那个（在监听的候选里挑）。
func (r probeOnceResult) judgedPort(baseline map[int]bool) int {
	for _, p := range r.ports {
		if p.Listening && p.Owner > 0 && r.hasPID(p.Owner) && !baseline[p.Owner] {
			return p.Port
		}
	}
	return 0
}

// ownerOf 某个端口的占用进程号（0 = 拿不到）。
func (r probeOnceResult) ownerOf(port int) int {
	for _, p := range r.ports {
		if p.Port == port {
			return p.Owner
		}
	}
	return 0
}

// settlePort 观察期要盯的那个端口。
//
// 优先用「占用者是本次启动的进程」的那个端口 —— 那正是判定就绪时用的端口。
// 认不出占用者时（应用不是 java 进程、远端没权限看别人的占口）退一步：
// 先用健康检查打的那个端口，再用任何一个在监听的候选端口。
//
// 不退这一步的后果：非 java 应用靠健康检查判就绪时没人知道端口号，
// 观察期会以为「端口不通 + 扫不到 java 进程」= 应用死了 —— 白白误判失败。
func (r probeOnceResult) settlePort(baseline map[int]bool) int {
	if p := r.judgedPort(baseline); p > 0 {
		return p
	}
	if r.httpPort > 0 {
		for _, p := range r.ports {
			if p.Port == r.httpPort && p.Listening {
				return p.Port
			}
		}
	}
	return r.listeningPort()
}

// listeningPortOf 在监听的端口。
//
// 一个进程可能同时监听好几个端口（业务端口 + 管理端口 + 随机端口）。
// 优先挑**真的回过 HTTP** 的那个 —— 那才是应用对外服务的那个。
// 全都不回 HTTP 也照样算就绪：socket 已经 LISTEN，说明应用起来了。
func listeningPortOf(ports []portState) int {
	for _, p := range ports {
		if p.Listening && p.responds() {
			return p.Port
		}
	}
	for _, p := range ports {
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
func (r probeOnceResult) notReadyReason(baseline map[int]bool) string {
	if r.pid <= 0 {
		return "应用进程尚未出现"
	}
	// 只认得到部署前就存在的旧进程 —— 本次启动的那个压根没起来。
	if fresh := r.freshPID(baseline); fresh == 0 {
		return fmt.Sprintf("只找到部署前就存在的旧进程（PID %d），本次启动的进程没有起来", r.pid)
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
func probeOnce(ctx context.Context, conn *sshx.Conn, opt ProbeOptions) probeOnceResult {
	out, err := conn.ExecCaptureCtx(ctx, probeCommand(opt), probeExecTimeout)
	if err != nil && strings.TrimSpace(out) == "" {
		// 命令压根没跑成 —— ran 保持 false，调用方不能把它当成「应用没起来」。
		return probeOnceResult{ran: false}
	}
	r := parseProbeOutput(out)
	// 健康检查打在哪个端口上 —— 判断「应答的是不是老进程」要用。
	r.httpPort = urlPort(opt.URL)
	return r
}

// parsePortLine 解析一行端口信息。
//
// 格式： 端口:是否在监听:HTTP 响应码[:占用进程号]
//
// 例： 9500:1:200:31001
func parsePortLine(l string) (portState, bool) {
	parts := strings.Split(l, ":")
	if len(parts) < 2 {
		return portState{}, false
	}
	p, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || p <= 0 || p > 65535 {
		return portState{}, false
	}
	st := portState{Port: p, Listening: parts[1] == "1", HTTP: "-"}
	if len(parts) >= 3 {
		st.HTTP = parts[2]
	}
	if len(parts) >= 4 {
		if o, err := strconv.Atoi(strings.TrimSpace(parts[3])); err == nil && o > 0 {
			st.Owner = o
		}
	}
	return st, true
}

// parseProbeOutput 解析探活命令的输出。
func parseProbeOutput(out string) probeOnceResult {
	r := probeOnceResult{}
	lines := strings.Split(out, "\n")
	// 末尾的换行会切出一个空串，那不是日志内容。
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	// 日志段的结构是：
	//   __DT_FILE__ <绝对路径>
	//   __DT_BODY__
	//   <若干行>
	//   __DT_FILE__ <下一个文件>
	//   ...
	// 同一段里可能有好几个文件（用户日志在 logs/ 子目录，还有归档目录）。
	var curFile string
	var curLines []string
	inBody := false
	flush := func() {
		if curFile == "" {
			return
		}
		r.logs = append(r.logs, ProbeLogFile{File: curFile, Lines: curLines})
		r.logTail = append(r.logTail, curLines...)
		curFile = ""
		curLines = nil
	}

	section := ""
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)

		// 标记有可能被粘在上一行尾巴上（远端日志末尾没有换行符时）。
		//
		// 所以不能只比对「整行等于标记」—— 粘住就匹配不上，
		// 整段端口信息会被当成日志正文丢掉，端口归属这一层判定等于没做。
		// 这里改成「行内包含标记」，并把粘住的前半截还原成日志正文。
		if i := strings.Index(trimmed, "__PORTS__"); i >= 0 {
			if head := strings.TrimRight(trimmed[:i], " \t"); head != "" && section == "logs" && inBody && curFile != "" {
				curLines = append(curLines, head)
			}
			flush()
			section = "ports"
			if rest := strings.TrimSpace(trimmed[i+len("__PORTS__"):]); rest != "" {
				if st, ok := parsePortLine(rest); ok {
					r.ports = append(r.ports, st)
				}
			}
			continue
		}
		if i := strings.Index(trimmed, "__HTTP__"); i >= 0 {
			flush()
			section = "http"
			if rest := strings.TrimSpace(trimmed[i+len("__HTTP__"):]); rest != "" {
				r.http = strings.TrimSpace(r.http + rest)
			}
			continue
		}

		if section == "logs" {
			switch {
			case strings.HasPrefix(trimmed, "__DT_FILE__"):
				flush()
				curFile = strings.TrimSpace(strings.TrimPrefix(trimmed, "__DT_FILE__"))
				inBody = false
				continue
			case trimmed == "__DT_BODY__":
				inBody = true
				continue
			}
			if inBody && curFile != "" {
				curLines = append(curLines, line)
			}
			continue
		}

		switch trimmed {
		case "__PID__":
			section = "pid"
			continue
		case "__PIDS__":
			section = "pids"
			continue
		case "__LOGS__":
			section = "logs"
			continue
		}

		switch section {
		case "pid":
			if v, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && v > 0 && r.pid == 0 {
				r.pid = v
			}
		case "pids":
			// 一行里可能有多个进程号（空格分隔）。
			for _, f := range strings.Fields(line) {
				if v, err := strconv.Atoi(f); err == nil && v > 0 {
					r.pids = append(r.pids, v)
				}
			}
		case "ports":
			l := trimmed
			if l == "" {
				continue
			}
			if st, ok := parsePortLine(l); ok {
				r.ports = append(r.ports, st)
			}
		case "http":
			r.http = strings.TrimSpace(r.http + trimmed)
		}
	}
	flush()
	if len(r.logs) > 0 {
		r.logFile = r.logs[0].File
	}
	// 能走到这里说明命令跑成了、输出也解析了 —— ran 置 true。
	r.ran = true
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
# 部署目录的真实路径 —— 目录里带软链时，/proc/<pid>/cwd 给的是真实路径，
# 跟字面路径对不上，两个都留着比。
_realdir=$(readlink -f "$_dir" 2>/dev/null)
echo '__PID__'
_pid=""
_pid_any=""
# _pids：所有命令行里带着这个 jar 的进程号（空格分隔）。
#
# 不能只认一个 —— 线上可能同时留着上一版的老进程。只认一个的话，
# "认到的那个是老进程"和"认到的那个是新进程"根本分不清：
# 老进程占着端口时，探活会把它的端口当成本次启动成功的证据。
_pids=""
for _d in /proc/[0-9]*; do
  _c=""
  # 先用 test 判一下（内建，零 fork）：/proc 不可用时 glob 会原样展开，
  # 直接重定向会报错刷 stderr。
  [ -r "$_d/comm" ] || continue
  # 注意：不能用 "|| continue" —— read 读到**没有换行符**的文件时返回非 0，
  # 会把这个进程误当成"没读到"。读不到就让它留空，由下面的 case 过滤。
  read -r _c < "$_d/comm" 2>/dev/null
  case "$_c" in java*) ;; *) continue ;; esac
  _cwd=$(readlink "$_d/cwd" 2>/dev/null)
  _match=0
  if tr '\0' ' ' < "$_d/cmdline" 2>/dev/null | grep -qF -- "$_jar"; then _match=1; fi
  # 认「同一个应用」不能只认 jar 名：两次部署之间 jar 改名了
  # （app-1.1.0.jar → app-1.2.0.jar），上一版进程的命令行里没有新 jar 名，
  # 按名字找根本找不着它 —— 老进程占着端口时就会被当成「别的程序占端口」。
  #
  # 补一条「工作目录 == 部署目录」：同一个应用就是从这个目录起的。
  if [ "$_match" = "0" ] && [ -n "$_cwd" ]; then
    if [ "$_cwd" = "$_dir" ]; then _match=1; fi
    if [ "$_match" = "0" ] && [ -n "$_realdir" ] && [ "$_cwd" = "$_realdir" ]; then _match=1; fi
  fi
  if [ "$_match" = "1" ]; then
    _p=${_d#/proc/}
    _pids="$_pids $_p"
    [ -z "$_pid_any" ] && _pid_any=$_p
    if [ -z "$_pid" ] && [ -n "$_cwd" ]; then
      if [ "$_cwd" = "$_dir" ] || { [ -n "$_realdir" ] && [ "$_cwd" = "$_realdir" ]; }; then _pid=$_p; fi
    fi
  fi
done
if [ -z "$_pids" ]; then
  # 没有 /proc 的机器（少见）退回 ps。
  # 同样放宽：命令行里带 jar 名 **或** 带部署目录的都算。
  _pids=$(ps -eo pid=,comm=,args= 2>/dev/null | awk -v j="$_jar" -v d="$_dir" '$2 ~ /java/ && (index($0,j) || (length(d) > 4 && index($0,d))) {print $1}')
fi
if [ -z "$_pid" ]; then
  _pid="$_pid_any"
fi
if [ -z "$_pid" ]; then
  for _p in $_pids; do _pid=$_p; break; done
fi
echo "$_pid"
echo '__PIDS__'
echo "$_pids"

echo '__LOGS__'
_snap=@SNAP@
_start=@STARTUNIX@
_now=$(date +%s 2>/dev/null)
case "$_now" in ''|*[!0-9]*) _now=0 ;; esac
# ── 收集候选文件（纯 shell，零 fork）────────────────────────────────────────
# 用位置参数装路径：wc "$@" 能正确处理路径里的空格。
set --
_done=""
for _f in @CANDS@; do
  [ -f "$_f" ] || continue
  case "$_f" in
    /*) _abs="$_f" ;;
    *)  _abs="$_dir/$_f" ;;
  esac
  # 去重用**逐个比对**，不用 case 的通配匹配 ——
  # 路径里带 * ? [ ] 时，case 会把它当通配符，去重误判，那个日志文件就漏读了。
  _dup=0
  for _seen1 in $_done; do
    if [ "$_seen1" = "$_abs" ]; then _dup=1; break; fi
  done
  [ "$_dup" = "1" ] && continue
  _done="$_done $_abs"
  set -- "$@" "$_abs"
done
# ── 一次 wc 拿全部大小，一次 awk 算出每个文件该从哪个偏移读 ──────────────────
_todo=$(
  if [ $# -gt 0 ]; then
    {
      [ -n "$_snap" ] && printf '%s\n' "$_snap"
      echo '__CAND__'
      wc -c "$@" 2>/dev/null
    } | awk '
      $0 == "__CAND__" { cand = 1; next }
      !cand { i = index($0, "|"); if (i > 0) snap[substr($0, 1, i - 1)] = substr($0, i + 1); next }
      {
        path = $0
        sub(/^[ \t]*[0-9]+[ \t]+/, "", path)
        if (path == "total" || path == "") next
        size = $1 + 0
        if (path in snap) {
          old = snap[path] + 0
          if (size > old) printf "%s|%s|G\n", path, old
          else if (size < old) printf "%s|0|T\n", path
        } else {
          printf "%s|0|N\n", path
        }
      }
    '
  fi
)
_logport=""
_old_ifs=$IFS
IFS='
'
for _line in $_todo; do
  _p=${_line%%|*}
  _rest=${_line#*|}
  _off=${_rest%%|*}
  _kind=${_rest#*|}
  [ -n "$_p" ] || continue
  if [ "$_kind" != "G" ]; then
    # 新文件 / 被截断重写：整份都算新的，但要确认确实是这次动的
    _mt=$(stat -c %Y "$_p" 2>/dev/null) || _mt=$(stat -f %m "$_p" 2>/dev/null) || _mt=''
    case "$_mt" in ''|*[!0-9]*) continue ;; esac
    if [ "$_start" -gt 0 ]; then
      [ "$_mt" -ge "$_start" ] || continue
    else
      [ "$_now" -gt 0 ] || continue
      [ $((_now - _mt)) -le 600 ] || continue
    fi
    _off=0
  fi
  echo "__DT_FILE__ $_p"
  echo '__DT_BODY__'
  tail -c +$((_off + 1)) "$_p" 2>/dev/null | tail -c @MAXBYTES@ | tail -n @LOGLINES@
  if [ -z "$_logport" ]; then
    _lp=$(tail -c +$((_off + 1)) "$_p" 2>/dev/null | grep -a -i -m1 'started on port' | sed 's/.*started on port[^0-9]*\([0-9][0-9]*\).*/\1/')
    case "$_lp" in ''|*[!0-9]*) ;; *) _logport=$_lp ;; esac
  fi
done
IFS=$_old_ifs
# IFS 原本是空的话，恢复成空会让后面所有不带引号的展开都不再分词 ——
# $_owners / $_laddr 会整个变成一个词，脚本后半段全废。
# 这种情况下用 shell 的默认值。
case "$IFS" in '') IFS="$(printf ' \t\n')" ;; esac

# 补一个换行再往下走。
#
# 日志正文是 tail 出来的，**tail 不会给最后一行补换行符**。
# 远端日志文件末尾没有换行时（应用写到一半被 kill、异常堆栈没收尾、
# 非 Spring 应用随手写的日志……），下面的 __PORTS__ 会被粘在日志行尾：
#
#   ...Started App in 12.345 seconds__PORTS__
#
# 解析侧要求 __PORTS__ 独占一行，粘住就匹配不上 ——
# 整段端口信息（包括"这个端口是谁占着的"）会被当成日志正文丢掉，
# 端口归属这一层判定就等于没做，探活又会回到"端口在监听就算成功"。
echo

echo '__PORTS__'
# 一次把「监听表」和「端口 → 占用进程」都拿回来。
#
# _laddr   所有在监听的地址（拿来比对端口号）
# _owners  "端口:占用进程号" —— 占着这个端口的**是谁**
#
# _owners 是关键：光知道"端口在监听"没用，得知道**谁**占着。
# 上次留下的老进程还占着端口时，新版本根本绑不上这个端口、起来就退 ——
# 那时候报"成功"就是骗人。
_ss=$(ss -lntp 2>/dev/null)
_net=$(netstat -lntp 2>/dev/null)
_laddr=$(printf '%s\n%s\n' "$_ss" "$_net" | awk '{ if (NF >= 4 && ($1 == "LISTEN" || $6 == "LISTEN")) print $4 }')
_owners=$(printf '%s\n%s\n' "$_ss" "$_net" | awk '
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
[ -n "$_logport" ] && _cands="$_cands $_logport"
# 本次进程（_pids 里任意一个）持有的端口，也是候选。
for _o in $_owners; do
  case "$_o" in
    *:*) ;;
    *) continue ;;
  esac
  _op=${_o%%:*}
  _oq=${_o##*:}
  for _p in $_pids; do
    if [ "$_oq" = "$_p" ]; then _cands="$_cands $_op"; fi
  done
done
_seen=""
for _p in $_cands; do
  case " $_seen " in *" $_p "*) continue ;; esac
  _seen="$_seen $_p"
  _lis=0
  _is_listening "$_p" && _lis=1
  # 谁占着这个端口 —— 拿不到就是空（远端没权限看别人的进程占口）。
  _owner=""
  for _o in $_owners; do
    case "$_o" in
      "$_p":*) _owner=${_o#*:}; break ;;
    esac
  done
  _code="-"
  if command -v curl >/dev/null 2>&1; then
    _code=$(curl -s -o /dev/null -w '%{http_code}' -m @CURLTIMEOUT@ "http://127.0.0.1:$_p/" 2>/dev/null)
    [ -z "$_code" ] && _code="-"
  elif command -v wget >/dev/null 2>&1; then
    if wget -q -O /dev/null -T @CURLTIMEOUT@ "http://127.0.0.1:$_p/" 2>/dev/null; then _code=200; else _code=000; fi
  fi
  echo "$_p:$_lis:$_code:$_owner"
done

echo '__HTTP__'
@HTTPCMD@
}`

// probeCommand 拼出一次探活要执行的 shell 命令。
func probeCommand(opt ProbeOptions) string {
	dir := normalizeRemoteDir(opt.Dir)
	jar := strings.TrimSpace(opt.JarName)

	// 候选日志文件：部署目录往下 0~2 层的 *.log / *.out / nohup.out，
	// 加上用户显式指定的那个（老配置里可能还留着）。
	cands := strings.Join(logGlobPatterns, " ")
	if extra := strings.TrimSpace(opt.LogFile); extra != "" {
		extra = strings.ReplaceAll(extra, "\\", "/")
		cands += " " + shQuote(remoteAbsPath(dir, extra))
	}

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

	script := strings.NewReplacer(
		"@JAR@", shQuote(jar),
		"@DIR@", shQuote(dir),
		"@SNAP@", shQuote(opt.LogSnap.shell()),
		"@STARTUNIX@", strconv.FormatInt(opt.LogSnap.StartUnix, 10),
		"@CANDS@", cands,
		"@MAXBYTES@", strconv.Itoa(probeLogMaxBytes),
		"@LOGLINES@", strconv.Itoa(probeLogScan),
		"@CURLTIMEOUT@", strconv.Itoa(probeCurlTimeout),
		"@USERPORT@", userPort,
		"@HTTPCMD@", httpCmd,
	).Replace(probeScriptTemplate)

	return fmt.Sprintf("cd %s && %s", shQuote(dir), script)
}
