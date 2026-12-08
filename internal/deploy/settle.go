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
// 真机案例（2026-12-08 15:46，双弟 / shuangdi-v8-dev 跨分支部署）：
//
//	15:46:20.009  新实例启动（PID 31001）
//	15:46:27.372  Tomcat 绑上 9500 端口
//	15:46:50.602  Bean 循环依赖 → Application run failed → 进程退出
//
// 端口开了 23 秒，应用根本没起来。探活看到「端口在监听」就报了成功，
// 部署历史里留下一条 success —— 用户看到的正是「提示成功，其实项目根本没起来」。
//
// 所以端口/健康检查判就绪之后，还要**再稳一会儿**：
//   - 进程退出 → 这次启动失败；
//   - 日志里出现致命失败信息 → 这次启动失败；
//   - 应用自己报「Started X in Y seconds」→ 强证据，立刻收工（Spring Boot 常用）。
//
// 只对「端口 / 健康检查」判就绪生效：日志自报启动完成的本来就是强证据。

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

// settleVerdictOf 根据一轮复查的结果，决定观察期怎么走。
//
// pidAlive 是「盯着的那个进程还在不在」（用 kill -0 直接问的，不靠 jar 名匹配 ——
// 应用死掉之后扫描就扫不到任何同名进程了，靠匹配根本分不清
// 「它退出了」和「没匹配上」）。
//
// 拆成纯函数是为了能直接写用例 —— 这段逻辑是「假成功」的最后一道闸，
// 不能只靠人肉看代码保证它对。
func settleVerdictOf(one probeOnceResult, watchPID, readyPort int, pidAlive bool) (settleVerdict, string) {
	// ① 应用自报启动完成 —— 强证据，立刻收工。
	if m := startedRe.FindStringSubmatch(strings.Join(one.logTail, "\n")); m != nil {
		return settleOK, m[0]
	}
	// ② 日志里有明确的失败信息。
	if hit := fatalAfterStart(one.logTail); hit != "" {
		return settleFailed, "检测到启动失败：" + hit
	}
	// ③ 就绪的那个端口还在听 → 应用还在服务（可能被谁重新拉起来了），继续看着。
	if readyPort > 0 && one.portListening(readyPort) {
		return settleWatching, ""
	}
	// ④ 盯着的进程确实退出了 → 这次启动失败。
	if watchPID > 0 && !pidAlive {
		return settleFailed, fmt.Sprintf("应用进程 (PID %d) 起来之后又退出了 —— 它没能撑住", watchPID)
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
	deadline := time.Now().Add(window)
	for {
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

		// 盯着的进程还在不在 —— kill -0 只做存在性检查，不发信号。
		// 这一条最直接：进程没了就是没了。
		pidAlive := true
		if watchPID > 0 {
			alive, err := remotePIDAlive(conn, watchPID)
			if err == nil {
				pidAlive = alive
			}
			// 问不出来（SSH 抖了）时保持 pidAlive=true —— 不拿不确定当结论。
		}

		one := probeOnce(conn, opt)
		if !one.ran {
			// SSH 抖了一下 —— 这轮不算数，继续看。
			// （把「命令没跑成」当成「应用挂了」是误报，比多等一会儿严重得多。）
			continue
		}
		switch v, text := settleVerdictOf(one, watchPID, readyPort, pidAlive); v {
		case settleOK:
			return true, "", text
		case settleFailed:
			return false, text, ""
		}
	}
}

// remotePIDAlive 问远端「这个进程号还在不在」。
//
// kill -0 不发信号，只做存在性/权限检查 —— 对正在跑的应用没有副作用。
func remotePIDAlive(conn *sshx.Conn, pid int) (bool, error) {
	if conn == nil || pid <= 0 {
		return true, nil
	}
	out, err := conn.ExecCapture(fmt.Sprintf("kill -0 %d 2>/dev/null && echo alive || echo dead", pid))
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "alive", nil
}
