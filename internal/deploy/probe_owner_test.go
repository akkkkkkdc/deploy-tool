package deploy

import (
	"strings"
	"testing"
)

// 这一组用例盯的是「端口在监听 ≠ 本次启动成功」这件事。
//
// 线上最容易踩的坑：上一版的老进程还占着服务端口，新版本绑不上端口、
// 起来就退。探活如果只看"这个端口有没有在监听"，就会把老进程的端口
// 当成本次启动成功的证据，报出一个假的「部署成功」。

// TestJudgePortHeldByOldProcess 端口在监听，但占着它的是部署前就存在的旧进程 ——
// 必须判成没起来。
func TestJudgePortHeldByOldProcess(t *testing.T) {
	one := probeOnceResult{
		pid:  31002,
		pids: []int{31002, 31001},
		ports: []portState{
			{Port: 8802, Listening: true, HTTP: "-", Owner: 31002},
		},
	}
	baseline := map[int]bool{31002: true}
	alive, reason, _, source := judge(one, baseline)
	if alive {
		t.Fatalf("端口被旧进程占着时不能判成就绪（reason=%q）", reason)
	}
	if source != "" {
		t.Fatalf("没就绪时不应有判定来源，实际 %q", source)
	}
	if !strings.Contains(reason, "旧进程") || !strings.Contains(reason, "31002") {
		t.Fatalf("判定依据里应当说清是旧进程占着端口: %q", reason)
	}
}

// TestJudgePortOwnedByNewProcess 端口在监听，占着它的是本次部署新起的进程 ——
// 判成就绪。
func TestJudgePortOwnedByNewProcess(t *testing.T) {
	one := probeOnceResult{
		pid:  31001,
		pids: []int{31002, 31001},
		ports: []portState{
			{Port: 8802, Listening: true, HTTP: "-", Owner: 31001},
		},
	}
	baseline := map[int]bool{31002: true}
	alive, reason, _, source := judge(one, baseline)
	if !alive {
		t.Fatalf("本次启动的进程占着端口时应当判成就绪（reason=%q）", reason)
	}
	if source != "port" {
		t.Fatalf("判定来源应当是 port，实际 %q", source)
	}
}

// TestJudgeUnknownOwnerWithOldProcess 占用者认不出来（远端没权限），
// 但老进程还在跑 —— 不能报成功。
func TestJudgeUnknownOwnerWithOldProcess(t *testing.T) {
	one := probeOnceResult{
		pid:  31002,
		pids: []int{31002},
		ports: []portState{
			{Port: 8802, Listening: true, HTTP: "-", Owner: 0},
		},
	}
	baseline := map[int]bool{31002: true}
	alive, reason, _, _ := judge(one, baseline)
	if alive {
		t.Fatalf("老进程还在跑、占用者又认不出来时不能报成功（reason=%q）", reason)
	}
	if !strings.Contains(reason, "没能确认") {
		t.Fatalf("判定依据里应当说清占用者认不出来: %q", reason)
	}
}

// TestJudgeUnknownOwnerNoOldProcess 占用者认不出来，但没有任何旧进程 ——
// 放宽成旧行为：端口在监听就算就绪（别因为权限问题把部署全判失败）。
func TestJudgeUnknownOwnerNoOldProcess(t *testing.T) {
	one := probeOnceResult{
		pid:  31001,
		pids: []int{31001},
		ports: []portState{
			{Port: 8802, Listening: true, HTTP: "-", Owner: 0},
		},
	}
	alive, reason, _, source := judge(one, nil)
	if !alive {
		t.Fatalf("没有旧进程时不该判失败（reason=%q）", reason)
	}
	if source != "port" {
		t.Fatalf("判定来源应当是 port，实际 %q", source)
	}
}

// TestJudgeOnlyOldProcess 没找到本次启动的进程，只找到部署前就在跑的那个 ——
// 判成没起来，并且要说清是哪个 PID。
func TestJudgeOnlyOldProcess(t *testing.T) {
	one := probeOnceResult{
		pid:  31002,
		pids: []int{31002},
		ports: []portState{
			{Port: 8802, Listening: false, HTTP: "-", Owner: 0},
		},
	}
	baseline := map[int]bool{31002: true}
	alive, reason, _, _ := judge(one, baseline)
	if alive {
		t.Fatal("只找到旧进程时不能判成就绪")
	}
	if !strings.Contains(reason, "旧进程") || !strings.Contains(reason, "31002") {
		t.Fatalf("判定依据里应当说清只找到旧进程: %q", reason)
	}
}

// TestJudgeForeignProcessHoldsPort 端口被一个**跟这个应用无关**的进程占着 ——
// 也不能算本次启动成功。
func TestJudgeForeignProcessHoldsPort(t *testing.T) {
	one := probeOnceResult{
		pid:  31001,
		pids: []int{31001},
		ports: []portState{
			{Port: 8802, Listening: true, HTTP: "-", Owner: 777},
		},
	}
	alive, reason, _, _ := judge(one, nil)
	if alive {
		t.Fatalf("端口被别的进程占着时不能判成就绪（reason=%q）", reason)
	}
	if !strings.Contains(reason, "别的进程") || !strings.Contains(reason, "777") {
		t.Fatalf("判定依据里应当说清被别的进程占着: %q", reason)
	}
}

// TestFatalHintApplicationRunFailed Spring Boot 启动失败时打的那行日志。
//
// 这行的重要性在于：很多应用按 ERROR 级别把日志分流到 industry-error.log，
// 那种情况下 "APPLICATION FAILED TO START" 横幅只打在控制台，**日志文件里没有**。
// 只认横幅就会漏判，然后端口检查又被旧进程占着的端口骗过去。
func TestFatalHintApplicationRunFailed(t *testing.T) {
	lines := []string{
		"2026-12-08 15:46:50.602 [main] ERROR o.s.boot.SpringApplication - Application run failed",
		"org.springframework.beans.factory.BeanCreationException: Error creating bean with name 'boardController': ...",
	}
	hit := fatalAfterStart(lines)
	if hit == "" {
		t.Fatal("必须认得出 Spring Boot 的启动失败日志")
	}
	if !strings.Contains(hit, "Application run failed") {
		t.Fatalf("失败特征应当原样返回: %q", hit)
	}
}

// TestProbeOutputRealWorldShape 用**真实格式**的探活输出跑一遍"解析 → 判定"。
//
// 这段输出是拿假的 ss / netstat 输出在 Git Bash 里真跑探活脚本得到的：
//   - 8802 是上一版老进程（PID 31002）占着的；
//   - 9500 是本次新进程（PID 31001）占着的；
//   - 9600 被一个跟本应用无关的进程（PID 777）占着。
func TestProbeOutputRealWorldShape(t *testing.T) {
	out := "__PID__\n31002\n__PIDS__\n31002 31001\n__PORTS__\n" +
		"8080:0:000:\n8802:1:000:31002\n9500:1:000:31001\n__HTTP__\n-\n"
	r := parseProbeOutput(out)
	if len(r.pids) != 2 {
		t.Fatalf("同名进程列表解析错误: %+v", r.pids)
	}
	if len(r.ports) != 3 {
		t.Fatalf("端口段应当解析出 3 个，实际 %d", len(r.ports))
	}
	// 9500 是本次新进程占着的 → 判就绪。
	alive, reason, _, source := judge(r, map[int]bool{31002: true})
	if !alive {
		t.Fatalf("本次新进程占着 9500 时应当判成就绪（reason=%q）", reason)
	}
	if source != "port" {
		t.Fatalf("判定来源应当是 port，实际 %q", source)
	}

	// 只剩老进程占着的 8802（新进程起来就退了）→ 判失败，并说清是谁占着。
	r2 := parseProbeOutput(strings.Replace(out,
		"8802:1:000:31002\n9500:1:000:31001\n", "8802:1:000:31002\n", 1))
	alive2, reason2, _, _ := judge(r2, map[int]bool{31002: true})
	if alive2 {
		t.Fatalf("只剩旧进程占着端口时不能判成就绪（reason=%q）", reason2)
	}
	if !strings.Contains(reason2, "31002") {
		t.Fatalf("判定依据里应当带上占着端口的旧进程号: %q", reason2)
	}
}

// TestJudgeNoBaselineBehavesLikeBefore 没有基线时，判定要跟以前一样宽松 ——
// 老用户库里没这个信息，不能因为拿不到基线就把部署全判失败。
func TestJudgeNoBaselineBehavesLikeBefore(t *testing.T) {
	one := probeOnceResult{
		pid:   4242,
		ports: []portState{{Port: 8080, Listening: true, HTTP: "200"}},
	}
	alive, reason, _, source := judge(one, nil)
	if !alive {
		t.Fatalf("没有基线时端口在监听就该判成就绪（reason=%q）", reason)
	}
	if source != "port" {
		t.Fatalf("判定来源应当是 port，实际 %q", source)
	}
}

// TestFreshPID 挑出的是部署之后才起来的那个进程。
func TestFreshPID(t *testing.T) {
	one := probeOnceResult{pid: 31002, pids: []int{31002, 31001}}
	baseline := map[int]bool{31002: true}
	if got := one.freshPID(baseline); got != 31001 {
		t.Fatalf("应当挑出新起的进程 31001，实际 %d", got)
	}
	if one.oldAlive(baseline) != true {
		t.Fatal("老进程还在时 oldAlive 应当为真")
	}
	only := probeOnceResult{pid: 31002, pids: []int{31002}}
	if got := only.freshPID(baseline); got != 0 {
		t.Fatalf("只有旧进程时不该有新进程，实际 %d", got)
	}
}

// TestFatalAfterStart 应用起来之后又崩了 —— 日志里既有"Started ... in ... seconds"
// 也有失败信息，这时必须判失败。
func TestFatalAfterStart(t *testing.T) {
	lines := []string{
		"2026-12-08 10:00:00 INFO  ... Starting App using Java 8",
		"2026-12-08 10:00:12 INFO  ... Started App in 12.3 seconds",
		"2026-12-08 10:05:00 ERROR ... APPLICATION FAILED TO START",
	}
	hit := fatalAfterStart(lines)
	if hit == "" {
		t.Fatal("启动之后出现的失败信息必须认出来")
	}
	if !strings.Contains(hit, "APPLICATION FAILED TO START") {
		t.Fatalf("失败特征应当原样返回: %q", hit)
	}
}

// TestFatalAfterStartEarlierFailure 先失败过一次、后来被拉起来并且成功启动完的 ——
// 不该再报错。
func TestFatalAfterStartEarlierFailure(t *testing.T) {
	lines := []string{
		"2026-12-08 10:00:00 ERROR ... APPLICATION FAILED TO START",
		"2026-12-08 10:00:20 INFO  ... Started App in 12.3 seconds",
	}
	if hit := fatalAfterStart(lines); hit != "" {
		t.Fatalf("启动完成之后的失败信息才算数，实际 %q", hit)
	}
}

// TestFatalAfterStartNoSuccess 日志里没有"启动完成"那行时，任何失败特征都算数。
func TestFatalAfterStartNoSuccess(t *testing.T) {
	lines := []string{
		"2026-12-08 10:00:00 INFO  ... Starting App using Java 8",
		"2026-12-08 10:00:01 ERROR ... Address already in use",
	}
	hit := fatalAfterStart(lines)
	if !strings.Contains(hit, "Address already in use") {
		t.Fatalf("失败特征应当认出来，实际 %q", hit)
	}
}

// TestParseProbeOutputOwnerAndPids 解析时要认得出"所有同名进程"和"端口的占用者"。
func TestParseProbeOutputOwnerAndPids(t *testing.T) {
	out := "__PID__\n" +
		"31002\n" +
		"__PIDS__\n" +
		"31002 31001\n" +
		"__PORTS__\n" +
		"8802:1:-:31002\n" +
		"9000:0:-:\n" +
		"__HTTP__\n" +
		"-\n"
	r := parseProbeOutput(out)
	if len(r.pids) != 2 || r.pids[0] != 31002 || r.pids[1] != 31001 {
		t.Fatalf("同名进程列表解析错误: %+v", r.pids)
	}
	if len(r.ports) != 2 {
		t.Fatalf("端口段应当解析出 2 个，实际 %d", len(r.ports))
	}
	if r.ports[0].Owner != 31002 {
		t.Fatalf("端口占用者解析错误: %+v", r.ports[0])
	}
	if r.ports[1].Owner != 0 {
		t.Fatalf("占用者拿不到时应当是 0: %+v", r.ports[1])
	}
}

// TestParseProbeOutputLegacyPorts 老格式（没有占用者字段）也得能解析 ——
// 远端脚本升级前的老输出不该解析不了。
func TestParseProbeOutputLegacyPorts(t *testing.T) {
	out := "__PID__\n4242\n__PORTS__\n8080:1:200\n"
	r := parseProbeOutput(out)
	if len(r.ports) != 1 || r.ports[0].Port != 8080 || !r.ports[0].Listening {
		t.Fatalf("老格式端口解析错误: %+v", r.ports)
	}
	if r.ports[0].Owner != 0 {
		t.Fatalf("老格式没有占用者，应当是 0: %+v", r.ports[0])
	}
}

// TestProbeCommandHasPortOwner 探活脚本必须把"谁占着这个端口"带回来 ——
// 没有它就没法区分本次启动的进程和上次留下的旧进程。
func TestProbeCommandHasPortOwner(t *testing.T) {
	cmd := probeCommand(ProbeOptions{Dir: "/opt/demo/app-a", JarName: "a.jar"})
	for _, want := range []string{
		"ss -lntp",
		"pid=[0-9]+",
		"__PIDS__",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("探活脚本应当包含 %q：\n%s", want, cmd)
		}
	}
	// 端口行要多带一段占用进程号。
	if !strings.Contains(cmd, `echo "$_p:$_lis:$_code:$_owner"`) {
		t.Fatalf("端口行应当带上占用进程号：\n%s", cmd)
	}
}

// TestJudgePortOwnedByFreshProcessReturnsAlive 端口在监听、占着它的是本次新起的进程 ——
// 判就绪。
//
// **但这恰恰是假成功的入口**：真机案例（2026-12-08 15:46）里，
// 新实例绑上 9500 之后 23 秒才因为 Bean 循环依赖崩掉 ——
// 端口是通的，应用根本没起来。
//
// 所以光靠这一条判成功不够，后面还有一道「稳定观察期」（settle.go）：
// 端口起来之后还得撑住，进程退了就算失败。
func TestJudgePortOwnedByFreshProcessReturnsAlive(t *testing.T) {
	one := probeOnceResult{
		pid:  31001,
		pids: []int{31001},
		ports: []portState{
			{Port: 9500, Listening: true, HTTP: "000", Owner: 31001},
		},
	}
	baseline := map[int]bool{}
	alive, reason, _, source := judge(one, baseline)
	if !alive {
		t.Fatalf("本次启动的进程占着端口时 judge 应当判就绪（reason=%q）", reason)
	}
	if source != "port" {
		t.Fatalf("判定来源应当是 port，实际 %q", source)
	}
}

// TestBaselineSet 基线集合的构造。
func TestBaselineSet(t *testing.T) {
	if baselineSet(nil) != nil {
		t.Fatal("空基线应当是 nil")
	}
	m := baselineSet([]int{100, 0, -1, 200})
	if len(m) != 2 || !m[100] || !m[200] {
		t.Fatalf("基线集合构造错误: %+v", m)
	}
}

// ── 健康检查这一路 ──────────────────────────────────────────────────────────
//
// 老配置里填了健康检查地址、上一版的老进程还占着那个端口时，
// 老进程会**替新进程应答 2xx** —— 照着它报「部署成功」，
// 新版本其实已经起不来。这跟端口那一层是同一个洞。

// TestJudgeHTTPAnsweredByOldProcess 健康检查有响应，但应答的是旧进程 —— 不能判成功。
func TestJudgeHTTPAnsweredByOldProcess(t *testing.T) {
	one := probeOnceResult{
		pid:      31001,
		pids:     []int{31002, 31001},
		http:     "200",
		httpPort: 8080,
		ports: []portState{
			{Port: 8080, Listening: true, HTTP: "200", Owner: 31002},
		},
	}
	baseline := map[int]bool{31002: true}
	alive, reason, _, _ := judge(one, baseline)
	if alive {
		t.Fatalf("应答的是旧进程时不能判成就绪（reason=%q）", reason)
	}
	if !strings.Contains(reason, "旧进程") {
		t.Fatalf("判定依据里应当说清是旧进程在应答: %q", reason)
	}
}

// TestJudgeHTTPAnsweredByNewProcess 应答的是本次启动的进程 —— 判成功。
func TestJudgeHTTPAnsweredByNewProcess(t *testing.T) {
	one := probeOnceResult{
		pid:      31001,
		pids:     []int{31002, 31001},
		http:     "200",
		httpPort: 8080,
		ports: []portState{
			{Port: 8080, Listening: true, HTTP: "200", Owner: 31001},
		},
	}
	baseline := map[int]bool{31002: true}
	alive, reason, _, source := judge(one, baseline)
	if !alive {
		t.Fatalf("本次启动的进程在应答时应当判成就绪（reason=%q）", reason)
	}
	if source != "http" {
		t.Fatalf("判定来源应当是 http，实际 %q", source)
	}
}

// TestJudgeHTTPUnattributableWithOldProcess 认不出应答的是谁（反向代理之类，
// 端口归别的程序管），但部署前就有同名进程还活着 —— 也不能凭这个判成功。
func TestJudgeHTTPUnattributableWithOldProcess(t *testing.T) {
	one := probeOnceResult{
		pid:      31001,
		pids:     []int{31002, 31001},
		http:     "200",
		httpPort: 80, // 不在候选端口里 → 认不出占用者
	}
	baseline := map[int]bool{31002: true}
	alive, reason, _, _ := judge(one, baseline)
	if alive {
		t.Fatalf("认不出应答的是谁、而老进程还活着时不能报成功（reason=%q）", reason)
	}
	if !strings.Contains(reason, "没能确认") {
		t.Fatalf("判定依据里应当说清认不出应答的是谁: %q", reason)
	}
}

// TestJudgeHTTPNormalNoOldProcess 一切正常（没有旧进程）—— 健康检查照常判成功。
func TestJudgeHTTPNormalNoOldProcess(t *testing.T) {
	one := probeOnceResult{
		pid:      31001,
		pids:     []int{31001},
		http:     "200",
		httpPort: 8080,
	}
	alive, reason, _, source := judge(one, map[int]bool{})
	if !alive {
		t.Fatalf("正常情况下健康检查应当判成就绪（reason=%q）", reason)
	}
	if source != "http" {
		t.Fatalf("判定来源应当是 http，实际 %q", source)
	}
}

// TestURLPort 健康检查 URL 的端口解析。
func TestURLPort(t *testing.T) {
	cases := map[string]int{
		"http://127.0.0.1:8080/health":            8080,
		"http://127.0.0.1:8080":                   8080,
		"https://example.com:443/actuator/health": 443,
		"http://[::1]:9500/actuator":              9500,
		"http://user:pw@host:1234/x":              1234,
		"http://example.com/health":               0,
		"":                                        0,
		"http://example.com:99999/x":              0,
	}
	for u, want := range cases {
		if got := urlPort(u); got != want {
			t.Errorf("urlPort(%q) = %d，期望 %d", u, got, want)
		}
	}
}
