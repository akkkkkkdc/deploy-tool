package deploy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"deploytool/internal/sshx"
)

// ── 稳定观察期（settle）───────────────────────────────────────────────────────
//
// 「端口开始监听」**不等于**「应用起来了」。
//
// 真机案例（2026-12-08 15:46，跨分支部署）：
//
//	15:46:20.009  新实例启动
//	15:46:27.372  Tomcat 绑上 9500 端口
//	15:46:50.602  Bean 循环依赖 → Application run failed → 进程退出
//
// 端口开了 23 秒，应用根本没起来。探活看到「端口在监听」就报了成功，
// 部署历史里留下一条 success —— 用户看到的正是「提示成功，其实项目根本没起来」。
//
// 所以判就绪之后还要**再稳一会儿**：
//   - 进程退出 → 这次启动失败；
//   - 日志里出现致命失败信息 → 这次启动失败；
//   - 应用自己报「Started X in Y seconds」→ 强证据，立刻收工（Spring Boot 常用）。
//
// 观察期对**所有**判定来源都生效（日志自报启动完成的也一样）：
// 日志里的「Started」也可能是上一轮残留的 —— 快照失败时探活会退回
// 「读最近若干分钟内改过的文件」，里面混着上一轮的内容。

// settleVerdict 观察期里一轮复查的结论。
type settleVerdict int

const (
	// settleWatching 还没结论，继续看。
	settleWatching settleVerdict = iota
	// settleOK 稳住了。
	settleOK
	// settleFailed 挂了。
	settleFailed
)

// settleInput 观察期一轮复查看到的东西。
type settleInput struct {
	// one 这一轮探活的结果。
	one probeOnceResult
	// watchPID 盯着还活不活的那个进程号（0 = 没盯上）。
	watchPID int
	// readyPort 判就绪时用的那个端口（0 = 不知道）。
	readyPort int
	// pidAlive 盯着的进程还在不在（kill -0 的结果）。
	pidAlive bool
	// noProcess 一个同名进程都扫不到（应用已经不在了）。
	noProcess bool
	// trustLog 日志内容能不能信（快照成功才可信）。
	//
	// 不可信时不能拿日志里的「Started」当证据 —— 那可能是上一轮留下的。
	trustLog bool
}

// settleVerdictOf 根据一轮复查的结果，决定观察期怎么走。
//
// 拆成纯函数是为了能直接写用例 —— 这段逻辑是「假成功」的最后一道闸，
// 不能只靠人肉看代码保证它对。
func settleVerdictOf(in settleInput) (settleVerdict, string) {
	// ① 应用自报启动完成 —— 强证据，立刻收工。
	//
	// 只有日志可信时才算数：快照失败时读到的内容可能混着上一轮的
	// 「Started App in 57.5 seconds」，拿它当证据就是拿旧日志糊弄用户。
	if in.trustLog {
		if m := startedRe.FindStringSubmatch(strings.Join(in.one.logTail, "\n")); m != nil {
			return settleOK, m[0]
		}
		// ② 日志里有明确的失败信息。
		if hit := fatalAfterStart(in.one.logTail); hit != "" {
			return settleFailed, "检测到启动失败：" + hit
		}
	}
	// ③ 就绪的那个端口还在听 → 应用还在服务（可能被谁重新拉起来了），继续看着。
	if in.readyPort > 0 && in.one.portListening(in.readyPort) {
		return settleWatching, ""
	}
	// ④ 盯着的进程确实退出了 → 这次启动失败。
	if in.watchPID > 0 && !in.pidAlive {
		return settleFailed, fmt.Sprintf("应用进程 (PID %d) 起来之后又退出了 —— 它没能撑住", in.watchPID)
	}
	// ⑤ 一个同名进程都扫不到 → 应用已经不在了。
	//
	// 这条管的是「日志里那条 Started 是上一轮残留」的情况：
	// 应用早没了，日志还在，端口也不通 —— 不能报成功。
	if in.noProcess {
		return settleFailed, "应用进程已经不在了 —— 端口不通，日志里的启动完成信息多半是上一轮留下的"
	}
	// 其余情况（认不出进程号、SSH 抖动…）—— 不下结论，继续看。
	return settleWatching, ""
}

// settleWatch 稳定观察期。
//
// 返回 ok=false 表示这次部署该判失败，reason 是给用户看的一句话。
// startupText 非空表示期间拿到了「应用自报的启动耗时」。
func settleWatch(ctx context.Context, conn *sshx.Conn, opt ProbeOptions,
	watchPID, readyPort int) (ok bool, reason string, startupText string) {
	window := settleWindowOf(opt)
	if window <= 0 {
		return true, "", ""
	}
	trustLog := opt.LogSnap.OK
	deadline := time.Now().Add(window)
	// noProcessRounds 连续几轮扫不到进程。
	//
	// 一次扫不到可能是 /proc 读抖了，连着两轮才算数 —— 误判失败比多等一会儿严重得多。
	noProcessRounds := 0
	for {
		// 用户取消了 —— 立刻停，别再碰远端。
		if ctx.Err() != nil {
			return false, "探活已取消", ""
		}

		// 盯着的进程还在不在 —— kill -0 只做存在性检查，不发信号。
		pidAlive := true
		if watchPID > 0 {
			alive, err := remotePIDAlive(ctx, conn, watchPID)
			if err == nil {
				pidAlive = alive
			}
			// 问不出来（SSH 抖了）时保持 pidAlive=true —— 不拿不确定当结论。
		}

		one := probeOnce(ctx, conn, opt)
		if one.ran {
			if len(one.pids) == 0 && one.pid == 0 {
				noProcessRounds++
			} else {
				noProcessRounds = 0
			}
			switch v, text := settleVerdictOf(settleInput{
				one:       one,
				watchPID:  watchPID,
				readyPort: readyPort,
				pidAlive:  pidAlive,
				noProcess: noProcessRounds >= 2,
				trustLog:  trustLog,
			}); v {
			case settleOK:
				return true, "", text
			case settleFailed:
				return false, text, ""
			}
		}
		// one.ran == false → SSH 抖了一下，这一轮不算数，继续看。

		wait := time.Until(deadline)
		if wait <= 0 {
			return true, "", ""
		}
		if wait > probeSettleInterval {
			wait = probeSettleInterval
		}
		select {
		case <-ctx.Done():
			return false, "探活已取消", ""
		case <-time.After(wait):
		}
	}
}

// remotePIDAlive 问远端「这个进程号还在不在」。
//
// kill -0 不发信号，只做存在性/权限检查 —— 对正在跑的应用没有副作用。
func remotePIDAlive(ctx context.Context, conn *sshx.Conn, pid int) (bool, error) {
	if conn == nil || pid <= 0 {
		return true, nil
	}
	out, err := conn.ExecCaptureCtx(ctx, fmt.Sprintf("kill -0 %d 2>/dev/null && echo alive || echo dead", pid), probeExecTimeout)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "alive", nil
}
