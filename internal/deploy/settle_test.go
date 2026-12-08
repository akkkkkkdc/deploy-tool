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
//	15:46:27.372  Tomcat 绑上服务端口
//	15:46:50.602  Bean 循环依赖 → 进程退出（端口开了 23 秒）
//
// 观察期就是最后那道闸：端口起来之后还得撑住。

// TestSettleVerdictProcessGone 盯着的进程没了（kill -0 问到了）、端口也不再听 ——
// 这次启动失败。
//
// 这正是真机案例：端口开了 23 秒，应用崩掉，端口释放，进程消失。
func TestSettleVerdictProcessGone(t *testing.T) {
	in := settleInput{
		one: probeOnceResult{
			ports: []portState{
				{Port: 9500, Listening: false, HTTP: "-", Owner: 0},
			},
		},
		watchPID:  31001,
		readyPort: 9500,
		pidAlive:  false,
		trustLog:  true,
	}
	v, text := settleVerdictOf(in)
	if v != settleFailed {
		t.Fatalf("进程没了就该判失败，实际 %v（%q）", v, text)
	}
	if !strings.Contains(text, "31001") {
		t.Fatalf("判定依据里应当写清是哪个进程退了: %q", text)
	}
}

// TestSettleVerdictProcessAlive 进程还在 —— 继续观察。
func TestSettleVerdictProcessAlive(t *testing.T) {
	in := settleInput{
		one: probeOnceResult{
			pid:  31001,
			pids: []int{31001},
			ports: []portState{
				{Port: 9500, Listening: true, HTTP: "200", Owner: 31001},
			},
		},
		watchPID:  31001,
		readyPort: 9500,
		pidAlive:  true,
		trustLog:  true,
	}
	v, text := settleVerdictOf(in)
	if v != settleWatching {
		t.Fatalf("进程还在就该继续观察，实际 %v（%q）", v, text)
	}
}

// TestSettleVerdictStartedLine 应用自报启动完成 —— 强证据，立刻收工。
func TestSettleVerdictStartedLine(t *testing.T) {
	in := settleInput{
		one: probeOnceResult{
			pid:     31001,
			pids:    []int{31001},
			logTail: []string{"2026-12-08 16:09:07 INFO  Started App in 61.291 seconds"},
		},
		watchPID: 31001,
		pidAlive: true,
		trustLog: true,
	}
	v, text := settleVerdictOf(in)
	if v != settleOK {
		t.Fatalf("应用自报启动完成就该收工，实际 %v（%q）", v, text)
	}
	if !strings.Contains(text, "61.291") {
		t.Fatalf("应当把应用自报的启动耗时带出来: %q", text)
	}
}

// TestSettleVerdictStaleStartedLine 日志不可信时（快照失败），
// 上一轮残留的「Started App in 57.5 seconds」**不能**当证据。
//
// 这条最要紧：快照失败时探活会退回「读最近若干分钟内改过的文件」，
// 里面混着上一轮的内容 —— 拿它判成功就是拿旧日志糊弄用户。
func TestSettleVerdictStaleStartedLine(t *testing.T) {
	in := settleInput{
		one: probeOnceResult{
			logTail: []string{"2026-12-08 09:54:19 INFO  Started App in 57.544 seconds"},
		},
		watchPID:  31001,
		readyPort: 9500,
		pidAlive:  false,
		noProcess: true,
		trustLog:  false,
	}
	v, text := settleVerdictOf(in)
	if v == settleOK {
		t.Fatalf("日志不可信时残留的 Started 不能当成功证据（%q）", text)
	}
	if v != settleFailed {
		t.Fatalf("进程已经没了就该判失败，实际 %v（%q）", v, text)
	}
}

// TestSettleVerdictFatalLog 日志里写了启动失败 —— 这次启动失败。
func TestSettleVerdictFatalLog(t *testing.T) {
	in := settleInput{
		one: probeOnceResult{
			pid:  31001,
			pids: []int{31001},
			logTail: []string{
				"2026-12-08 15:46:50.602 [main] ERROR o.s.boot.SpringApplication - Application run failed",
			},
		},
		watchPID: 31001,
		pidAlive: true,
		trustLog: true,
	}
	v, text := settleVerdictOf(in)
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
	in := settleInput{
		one: probeOnceResult{
			pid:  31002,
			pids: []int{31002},
			ports: []portState{
				{Port: 9500, Listening: true, HTTP: "200", Owner: 31002},
			},
		},
		watchPID:  31001,
		readyPort: 9500,
		pidAlive:  false,
		trustLog:  true,
	}
	v, text := settleVerdictOf(in)
	if v != settleWatching {
		t.Fatalf("端口还在听就不该判失败，实际 %v（%q）", v, text)
	}
}

// TestSettleVerdictNoProcess 一个同名进程都扫不到 —— 应用已经不在了。
func TestSettleVerdictNoProcess(t *testing.T) {
	in := settleInput{
		watchPID:  0,
		readyPort: 9500,
		pidAlive:  true,
		noProcess: true,
		trustLog:  true,
	}
	v, text := settleVerdictOf(in)
	if v != settleFailed {
		t.Fatalf("一个进程都没有就该判失败，实际 %v（%q）", v, text)
	}
	if !strings.Contains(text, "已经不在了") {
		t.Fatalf("判定依据里要说清进程已经没了: %q", text)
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

// TestSettlePortPrefersOwnedPort 占用者是本次启动的进程时，
// 观察期盯的就是判定就绪时用的那个端口。
func TestSettlePortPrefersOwnedPort(t *testing.T) {
	one := probeOnceResult{
		pids: []int{31001},
		ports: []portState{
			{Port: 8080, Listening: true, HTTP: "200", Owner: 999},
			{Port: 9500, Listening: true, HTTP: "-", Owner: 31001},
		},
		httpPort: 8080,
	}
	if got := one.settlePort(map[int]bool{}); got != 9500 {
		t.Fatalf("该盯占用者是本次进程的端口，实际 %d", got)
	}
}

// TestSettlePortFallsBackToHealthCheckPort 认不出端口占用者时，
// 观察期要盯健康检查用的那个端口。
//
// 这条兜底很要紧：非 java 应用（进程扫描只认 java）靠健康检查判就绪时，
// 端口号没人知道 —— 观察期会以为「端口不通 + 扫不到 java 进程」= 应用死了，
// 白白把一次成功的部署判成失败。
func TestSettlePortFallsBackToHealthCheckPort(t *testing.T) {
	one := probeOnceResult{
		ports: []portState{
			{Port: 8080, Listening: true, HTTP: "200", Owner: 4242},
		},
		httpPort: 8080,
	}
	if got := one.settlePort(map[int]bool{}); got != 8080 {
		t.Fatalf("该退回健康检查的端口，实际 %d", got)
	}
}

// TestSettleWatchAgainstFakeServer 拿真的 SSH 通道跑一遍观察期。
//
// 假服务器只认「kill -0 <pid>」这条命令：pid 等于它配置的存活进程号就是 alive，
// 其余都是 dead —— 正好够验证「进程退了要判失败」这条。
func TestSettleWatchAgainstFakeServer(t *testing.T) {
	// ① 远端上什么都没有了（没有活着的进程、端口也不通）→ 观察期要判失败。
	dead, err := fakeserver.Start(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer dead.Close()
	connDead := dialFake(t, dead)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ok, reason, _ := settleWatch(ctx, connDead, ProbeOptions{SettleWindow: 2}, 55555, 9500)
	if ok {
		t.Fatal("进程已经退出了，观察期应当判失败")
	}
	if !strings.Contains(reason, "55555") && !strings.Contains(reason, "已经不在了") {
		t.Fatalf("理由里应当说清进程没了: %q", reason)
	}

	// ② 进程还活着、端口还在听 → 观察期平安结束。
	alive, err := fakeserver.Start(t.TempDir(), 31001)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer alive.Close()
	connAlive := dialFake(t, alive)

	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel2()
	ok2, reason2, _ := settleWatch(ctx2, connAlive, ProbeOptions{SettleWindow: 1}, 31001, 9500)
	if !ok2 {
		t.Fatalf("进程还活着时观察期应当通过，实际理由 %q", reason2)
	}
}
