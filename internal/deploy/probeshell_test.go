package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ── 这些用例的价值 ───────────────────────────────────────────────────────────
//
// 探活脚本和基线脚本都是**拼出来的字符串**：界面上看不出来，
// 编译器和 go vet 也发现不了问题。真服务器上炸的时候，
// 用户只看到一句「部署成功」或者一句莫名其妙的「端口占用」。
//
// 尤其要盯住「标记有没有被粘住」这种毛病：
// 远端日志最后一行没有换行符时，tail 不会补，
// __PORTS__ 会被粘在日志行尾 —— 解析侧要求它独占一行，粘住就匹配不上，
// 整段端口信息（包括"这个端口是谁占着的"）会被当成日志正文丢掉，
// 端口归属这一层判定等于没做，探活又回到「端口在监听就算成功」的老毛病。
//
// 所以必须在**真的 POSIX shell** 里跑一遍。
// 找不到 shell 的机器（CI 精简镜像）就跳过 —— 跳过比假绿好。

// shellPath 把本机路径转成 shell 能用的形式。
//
// Windows 上要转成 MSYS 风格（/c/Users/...），
// 否则 Git Bash 里 cd 'C:\Users\...' 会失败。
func shellPath(t *testing.T, sh, p string) string {
	t.Helper()
	p = filepath.ToSlash(p)
	if runtime.GOOS != "windows" {
		return p
	}
	out, err := exec.Command(sh, "-c", "cygpath -u "+shQuote(p)).CombinedOutput()
	if err != nil {
		t.Skipf("cygpath 用不了，跳过：%v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// fakeBin 造假的 ss / netstat 放进一个 bin 目录，返回它的 shell 路径。
func fakeBin(t *testing.T, sh, dir string, files map[string]string) string {
	t.Helper()
	bin := filepath.Join(dir, "fakebin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// MSYS 里没有可执行位就调不动 —— chmod 一下。
	args := make([]string, 0, len(files))
	for name := range files {
		args = append(args, shQuote(filepath.ToSlash(filepath.Join(bin, name))))
	}
	if out, err := exec.Command(sh, "-c", "chmod +x "+strings.Join(args, " ")).CombinedOutput(); err != nil {
		t.Fatalf("chmod 失败：%v\n%s", err, out)
	}
	return shellPath(t, sh, bin)
}

// fakeSS / fakeNetstat 是照着真机器的输出格式写的假命令。
//
// ss 的格式：  State Recv-Q Send-Q Local Address:Port Peer Address:Port Process
// netstat 的：Proto Recv-Q Send-Q Local Address Foreign Address State PID/程序名
//
// 两种都要能解析出「端口:占用进程号」—— 真实机器上两种命令不一定都装了。
const fakeSS = `#!/bin/sh
cat <<'EOF'
State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
LISTEN 0      4096   0.0.0.0:9500       0.0.0.0:*         users:(("java",pid=129359,fd=46))
EOF
`

const fakeNetstat = `#!/bin/sh
cat <<'EOF'
Active Connections
Proto  Recv-Q Send-Q Local Address  Foreign Address  State
tcp    0      0      0.0.0.0:9600     0.0.0.0:*        LISTEN      777/java
EOF
`

// TestProbeScriptKeepsPortsMarker 探活脚本在真的 shell 里跑，
// 端口段必须完整可解析 —— 包括日志最后一行没有换行符的情况。
func TestProbeScriptKeepsPortsMarker(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	base := t.TempDir()
	bin := fakeBin(t, sh, base, map[string]string{"ss": fakeSS, "netstat": fakeNetstat})

	// 部署目录（相对路径，靠 cd 进不去的问题：脚本自己会 cd）。
	deployDir := filepath.Join(base, "probe-dir")
	if err := os.MkdirAll(deployDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 日志最后一行**故意没有换行符** —— 这正是把标记粘住的那种日志。
	logBody := "2026-12-08 10:00:00 INFO  Tomcat started on port 9500\n" +
		"2026-12-08 10:00:01 ERROR 启动失败"
	if err := os.WriteFile(filepath.Join(deployDir, "app.log"), []byte(logBody), 0o644); err != nil {
		t.Fatal(err)
	}

	opt := ProbeOptions{
		Dir:     shellPath(t, sh, deployDir),
		JarName: "app.jar",
		Port:    9500,
	}
	cmd := "export PATH=" + shQuote(bin) + ":$PATH; " + probeCommand(opt)
	out, err := runShell(t, sh, base, cmd)
	if err != nil {
		t.Fatalf("探活脚本跑挂了：%v\n输出：\n%s", err, out)
	}

	// 标记必须独占一行 —— 被粘住就说明日志行尾的换行没补上。
	if !containsLine(out, "__PORTS__") {
		t.Fatalf("__PORTS__ 没有独占一行（多半是被日志末行粘住了）：\n%s", out)
	}
	if !containsLine(out, "__HTTP__") {
		t.Fatalf("__HTTP__ 没有独占一行：\n%s", out)
	}

	r := parseProbeOutput(out)
	if len(r.ports) == 0 {
		t.Fatalf("端口段没解析出来：\n%s", out)
	}
	var got portState
	for _, p := range r.ports {
		if p.Port == 9500 {
			got = p
		}
	}
	if got.Port == 0 {
		t.Fatalf("没解析出 9500 这个端口：%+v", r.ports)
	}
	if !got.Listening {
		t.Errorf("9500 应当是在监听的")
	}
	if got.Owner != 129359 {
		t.Errorf("9500 的占用进程应当是 129359，实际 %d", got.Owner)
	}

	// 日志正文也不能被吃掉。
	joined := strings.Join(r.logTail, "\n")
	if !strings.Contains(joined, "启动失败") {
		t.Errorf("日志正文没读全：\n%s", joined)
	}
}

// TestProbeScriptNetstatOnly 只有 netstat（没装 ss）时也要解析得出占用者。
func TestProbeScriptNetstatOnly(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	base := t.TempDir()
	bin := fakeBin(t, sh, base, map[string]string{"netstat": fakeNetstat})

	deployDir := filepath.Join(base, "probe-dir")
	if err := os.MkdirAll(deployDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deployDir, "app.log"),
		[]byte("2026-12-08 10:00:00 INFO started\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	opt := ProbeOptions{
		Dir:     shellPath(t, sh, deployDir),
		JarName: "app.jar",
		Port:    9600,
	}
	cmd := "export PATH=" + shQuote(bin) + ":$PATH; " + probeCommand(opt)
	out, err := runShell(t, sh, base, cmd)
	if err != nil {
		t.Fatalf("探活脚本跑挂了：%v\n输出：\n%s", err, out)
	}
	r := parseProbeOutput(out)
	var got portState
	for _, p := range r.ports {
		if p.Port == 9600 {
			got = p
		}
	}
	if got.Port == 0 {
		t.Fatalf("没解析出 9600 这个端口：%+v\n%s", r.ports, out)
	}
	if got.Owner != 777 {
		t.Errorf("9600 的占用进程应当是 777，实际 %d", got.Owner)
	}
}

// TestBaselineScriptRuns 基线脚本也要能在真的 shell 里跑通。
func TestBaselineScriptRuns(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	base := t.TempDir()
	bin := fakeBin(t, sh, base, map[string]string{"ss": fakeSS, "netstat": fakeNetstat})
	deployDir := filepath.Join(base, "probe-dir")
	if err := os.MkdirAll(deployDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dir := shellPath(t, sh, deployDir)
	cmd := "export PATH=" + shQuote(bin) + ":$PATH; cd " + shQuote(dir) + " && " + baselineScript(dir, "app.jar")
	out, err := runShell(t, sh, base, cmd)
	if err != nil {
		t.Fatalf("基线脚本跑挂了：%v\n输出：\n%s", err, out)
	}
	if !containsLine(out, "__BASE__") {
		t.Fatalf("基线脚本没有回显 __BASE__：\n%s", out)
	}
}

// TestProbeScriptPortFromLog 应用配置里没填服务端口（probe_port = 0）时，
// 候选端口要从**日志里应用自报的端口**来拿 —— 这是最常见的一种配置。
//
// 候选端口有三个来源：用户填的端口、日志里自报的端口、本次进程持有的端口。
// 第二个来源以前没有用例盖着，这里补上。
func TestProbeScriptPortFromLog(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	base := t.TempDir()
	bin := fakeBin(t, sh, base, map[string]string{"ss": fakeSS, "netstat": fakeNetstat})

	deployDir := filepath.Join(base, "probe-dir")
	if err := os.MkdirAll(deployDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 日志里自报端口 —— Spring Boot 的典型输出。
	logBody := "2026-12-08 10:00:00 INFO  Tomcat started on port 9500 (http)\n" +
		"2026-12-08 10:00:01 INFO  Started App in 8.2 seconds"
	if err := os.WriteFile(filepath.Join(deployDir, "app.log"), []byte(logBody), 0o644); err != nil {
		t.Fatal(err)
	}

	// 注意 Port 故意是 0：用户没填服务端口。
	opt := ProbeOptions{
		Dir:     shellPath(t, sh, deployDir),
		JarName: "app.jar",
	}
	cmd := "export PATH=" + shQuote(bin) + ":$PATH; " + probeCommand(opt)
	out, err := runShell(t, sh, base, cmd)
	if err != nil {
		t.Fatalf("探活脚本跑挂了：%v\n输出：\n%s", err, out)
	}
	r := parseProbeOutput(out)
	var got portState
	for _, p := range r.ports {
		if p.Port == 9500 {
			got = p
		}
	}
	if got.Port == 0 {
		t.Fatalf("没填服务端口时，应当从日志里自报的端口认出来：%+v\n%s", r.ports, out)
	}
	if !got.Listening {
		t.Errorf("9500 应当是在监听的")
	}
	if got.Owner != 129359 {
		t.Errorf("9500 的占用进程应当是 129359，实际 %d", got.Owner)
	}
}

// containsLine 判断某一行去掉首尾空白后是否正好等于 want。
func containsLine(out, want string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(strings.TrimRight(line, "\r")) == want {
			return true
		}
	}
	return false
}
