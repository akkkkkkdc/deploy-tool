package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"deploytool/internal/fakeserver"
)

// 这一组盯的是「就绪之后的稳定观察期」——
// 「端口开始监听」不等于「应用起来了」，真机案例就在这儿。
//
//	15:46:27.372  Tomcat 绑上 9500
//	15:46:50.602  Bean 循环依赖 → 进程退出（端口开了 23 秒）
//
// 观察期就是最后那道闸：端口起来之后还得撑住。

// TestSettleVerdictProcessGone 盯着的进程没了（kill -0 问到了）、端口也不再听 ——
// 这次启动失败。
//
// 这正是真机案例：端口开了 23 秒，应用崩掉，端口释放，进程消失。
func TestSettleVerdictProcessGone(t *testing.T) {
	one := probeOnceResult{
		ports: []portState{
			{Port: 9500, Listening: false, HTTP: "-", Owner: 0},
		},
	}
	v, text := settleVerdictOf(one, 31001, 9500, false)
	if v != settleFailed {
		t.Fatalf("进程没了就该判失败，实际 %v（%q）", v, text)
	}
	if !strings.Contains(text, "31001") {
		t.Fatalf("判定依据里应当写清是哪个进程退了: %q", text)
	}
}

// TestSettleVerdictProcessAlive 进程还在 —— 继续观察。
func TestSettleVerdictProcessAlive(t *testing.T) {
	one := probeOnceResult{
		pid:  31001,
		pids: []int{31001},
		ports: []portState{
			{Port: 9500, Listening: true, HTTP: "200", Owner: 31001},
		},
	}
	v, text := settleVerdictOf(one, 31001, 9500, true)
	if v != settleWatching {
		t.Fatalf("进程还在就该继续观察，实际 %v（%q）", v, text)
	}
}

// TestSettleVerdictStartedLine 应用自报启动完成 —— 强证据，立刻收工。
func TestSettleVerdictStartedLine(t *testing.T) {
	one := probeOnceResult{
		pid:     31001,
		pids:    []int{31001},
		logTail: []string{"2026-12-08 16:09:07 INFO  Started App in 61.291 seconds"},
	}
	v, text := settleVerdictOf(one, 31001, 9500, true)
	if v != settleOK {
		t.Fatalf("应用自报启动完成就该收工，实际 %v（%q）", v, text)
	}
	if !strings.Contains(text, "61.291") {
		t.Fatalf("应当把应用自报的启动耗时带出来: %q", text)
	}
}

// TestSettleVerdictFatalLog 日志里写了启动失败 —— 这次启动失败。
func TestSettleVerdictFatalLog(t *testing.T) {
	one := probeOnceResult{
		pid:  31001,
		pids: []int{31001},
		logTail: []string{
			"2026-12-08 15:46:50.602 [main] ERROR o.s.boot.SpringApplication - Application run failed",
		},
	}
	v, text := settleVerdictOf(one, 31001, 9500, true)
	if v != settleFailed {
		t.Fatalf("日志里写着启动失败就该判失败，实际 %v（%q）", v, text)
	}
	if !strings.Contains(text, "Application run failed") {
		t.Fatalf("判定依据里应当带上失败原文: %q", text)
	}
}

// TestSettleVerdictProcessGoneButPortAlive 老进程换了一个但端口还在听 ——
// 不能误判失败（可能是被谁重新拉起来了），继续观察。
func TestSettleVerdictProcessGoneButPortAlive(t *testing.T) {
	one := probeOnceResult{
		pid:  65169,
		pids: []int{65169},
		ports: []portState{
			{Port: 9500, Listening: true, HTTP: "200", Owner: 65169},
		},
	}
	v, text := settleVerdictOf(one, 31001, 9500, false)
	if v != settleWatching {
		t.Fatalf("端口还在听就不该判失败，实际 %v（%q）", v, text)
	}
}

// TestSettleWatchCancel 用户取消时要立刻停下来，别硬等观察期。
func TestSettleWatchCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ok, reason, _ := settleWatch(ctx, nil, ProbeOptions{}, 31001, 9500)
	if ok {
		t.Fatal("取消之后不该算观察通过")
	}
	if reason != "探活已取消" {
		t.Fatalf("取消时的理由应当是「探活已取消」，实际 %q", reason)
	}
}

// TestSettleWindowOf 观察期时长的取值规则。
func TestSettleWindowOf(t *testing.T) {
	if got := settleWindowOf(ProbeOptions{}); got != probeSettleWindow {
		t.Errorf("没配时应当用默认值 %s，实际 %s", probeSettleWindow, got)
	}
	if got := settleWindowOf(ProbeOptions{SettleWindow: 60}); got.Seconds() != 60 {
		t.Errorf("配了 60 秒应当是 60 秒，实际 %s", got)
	}
	if got := settleWindowOf(ProbeOptions{SettleWindow: -1}); got != 0 {
		t.Errorf("负数应当表示关掉观察期，实际 %s", got)
	}
}

// TestSettleWatchAgainstFakeServer 拿真的 SSH 通道跑一遍观察期。
//
// 假服务器只认「kill -0 <pid>」这条命令：pid 等于它配置的存活进程号就是 alive，
// 其余都是 dead —— 正好够验证「进程退了要判失败」这条。
func TestSettleWatchAgainstFakeServer(t *testing.T) {
	fr, err := fakeserver.Start(t.TempDir(), 31001)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	// 盯着的进程已经不在了（假服务器只认 31001 活着）→ 观察期要判失败。
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ok, reason, _ := settleWatch(ctx, conn, ProbeOptions{SettleWindow: 2}, 55555, 9500)
	if ok {
		t.Fatal("进程已经退出了，观察期应当判失败")
	}
	if !strings.Contains(reason, "55555") {
		t.Fatalf("理由里应当写清是哪个进程退了: %q", reason)
	}

	// 盯着的进程还活着 → 观察期平安结束。
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel2()
	ok2, reason2, _ := settleWatch(ctx2, conn, ProbeOptions{SettleWindow: 1}, 31001, 9500)
	if !ok2 {
		t.Fatalf("进程还活着时观察期应当通过，实际理由 %q", reason2)
	}
}
