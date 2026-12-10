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
// 备份 / 回滚 / 实况采集这三段脚本是**拼出来的字符串**：
// 界面上完全看不出来（它们根本不经过前端），编译器和 go vet 也发现不了。
// 真服务器上炸的时候，用户只看到一句「回滚失败」，根本查不出是哪一环坏了。
//
// 所以必须在**真的 POSIX shell** 里跑一遍。
// 找不到 shell 的机器（CI 精简镜像）就跳过 —— 跳过比假绿好。

// findShell 找一个能用的 POSIX shell；找不到返回空串。
func findShell() string {
	if runtime.GOOS == "windows" {
		for _, p := range []string{
			`C:\Program Files\Git\bin\bash.exe`,
			`C:\Program Files\Git\usr\bin\bash.exe`,
			`C:\Program Files (x86)\Git\bin\bash.exe`,
		} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	for _, n := range []string{"bash", "sh"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}

// runShell 在指定目录里跑一段脚本，返回合并输出和错误。
func runShell(t *testing.T, sh, dir, script string) (string, error) {
	t.Helper()
	cmd := exec.Command(sh, "-c", script)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestShellScriptsParse 语法检查：拼错的引号在这里就该炸。
func TestShellScriptsParse(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过脚本语法检查")
	}
	cases := map[string]string{
		"archive": archiveScript("app.jar"),
		"restore": restoreScript("app.jar", "app.jar.1700000000"),
		"facts":   remoteFactsScript("/tmp", 8080),
		// 默认启动命令里有一段「只停本部署目录的旧进程」的逻辑，
		// 基线扫描里有一段「认工作目录」的逻辑 —— 拼错了只有真跑才知道。
		"defaultstart": defaultStartCmd("/opt/app", "demo.jar"),
		"baseline":     baselineScript("/opt/app", "demo.jar"),
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := runShell(t, sh, t.TempDir(), script+" \n") // 追加换行：语法错误在这里报
			_ = out
			_ = err
			// 用 bash -n 只查语法，不执行。
			cmd := exec.Command(sh, "-n", "-c", script)
			if o, e := cmd.CombinedOutput(); e != nil {
				t.Fatalf("脚本语法有问题: %v\n%s\n脚本：\n%s", e, string(o), script)
			}
		})
	}
}

// TestArchiveScriptRunsUnderRealShell 真跑一遍备份脚本。
func TestArchiveScriptRunsUnderRealShell(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.jar"), []byte("old jar"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runShell(t, sh, dir, archiveScript("app.jar"))
	if err != nil {
		t.Fatalf("备份脚本跑挂了: %v\n输出:\n%s", err, out)
	}
	name := lastNonEmptyLine(out)
	if name == "" {
		t.Fatalf("脚本没有回显备份出来的文件名:\n%s", out)
	}
	if !validHistoryName(name) {
		t.Fatalf("回显的文件名不合法: %q", name)
	}
	if !strings.HasPrefix(name, "app.jar.") {
		t.Errorf("备份文件名应以 jar 名开头，实际 %q", name)
	}

	// 备份文件必须在，内容一致。
	backup := filepath.Join(dir, jarHistoryDir, name)
	b, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("备份文件不在: %v", err)
	}
	if string(b) != "old jar" {
		t.Errorf("备份内容不对: %q", string(b))
	}
	// 原 jar 必须还在（备份是拷贝，不是移动）。
	if _, err := os.Stat(filepath.Join(dir, "app.jar")); err != nil {
		t.Fatalf("原 jar 不见了: %v", err)
	}
}

// TestArchiveScriptNoRemoteJar 远端还没有这个 jar 时，脚本不该报错也不该建文件。
func TestArchiveScriptNoRemoteJar(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	dir := t.TempDir()
	out, err := runShell(t, sh, dir, archiveScript("app.jar"))
	if err != nil {
		t.Fatalf("没有 jar 时脚本不该失败: %v\n%s", err, out)
	}
	if lastNonEmptyLine(out) != "" {
		t.Errorf("没有 jar 时不该回显文件名，实际 %q", out)
	}
}

// TestArchiveScriptPrunesOldVersions 历史目录里的旧版本要被修剪到只留上限那么多。
func TestArchiveScriptPrunesOldVersions(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	dir := t.TempDir()
	hist := filepath.Join(dir, jarHistoryDir)
	if err := os.MkdirAll(hist, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.jar"), []byte("old jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 造 8 个比新备份更老的版本（时间戳小 → 排序在前）。
	for i := 0; i < 8; i++ {
		name := "app.jar.17000000" + string(rune('0'+i))
		if err := os.WriteFile(filepath.Join(hist, name), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runShell(t, sh, dir, archiveScript("app.jar"))
	if err != nil {
		t.Fatalf("备份脚本跑挂了: %v\n%s", err, out)
	}
	entries, err := os.ReadDir(hist)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != jarHistoryKeep {
		t.Errorf("历史里应只剩 %d 个版本，实际 %d 个", jarHistoryKeep, len(entries))
	}
}

// TestRestoreScriptRunsUnderRealShell 真跑一遍回滚脚本。
func TestRestoreScriptRunsUnderRealShell(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	dir := t.TempDir()
	hist := filepath.Join(dir, jarHistoryDir)
	if err := os.MkdirAll(hist, 0o755); err != nil {
		t.Fatal(err)
	}
	ver := "app.jar.1700000000"
	if err := os.WriteFile(filepath.Join(hist, ver), []byte("old jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 当前 jar 是坏的（模拟"新版本传坏了"）。
	if err := os.WriteFile(filepath.Join(dir, "app.jar"), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runShell(t, sh, dir, restoreScript("app.jar", ver))
	if err != nil {
		t.Fatalf("回滚脚本跑挂了: %v\n输出:\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "app.jar"))
	if err != nil {
		t.Fatalf("回滚后 jar 不见了: %v", err)
	}
	if string(b) != "old jar" {
		t.Errorf("回滚后内容不对: %q", string(b))
	}
	// 中间那个临时文件必须被 mv 掉，不能留在部署目录里。
	if _, err := os.Stat(filepath.Join(dir, "app.jar.dt-restore-tmp")); err == nil {
		t.Errorf("临时文件没被清掉")
	}
	// 换完以后部署目录里不能还留着任何回滚用的临时文件。
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.Contains(e.Name(), "dt-restore-tmp") {
			t.Errorf("回滚后还留着临时文件：%s", e.Name())
		}
	}
	// 历史条目不能被删（回滚之后还能再往前退）。
	if _, err := os.Stat(filepath.Join(hist, ver)); err != nil {
		t.Errorf("历史条目被删了: %v", err)
	}
}

// TestRestoreScriptMissingVersion 历史版本不存在时，脚本必须报错退出。
func TestRestoreScriptMissingVersion(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	dir := t.TempDir()
	out, err := runShell(t, sh, dir, restoreScript("app.jar", "app.jar.1700000000"))
	if err == nil {
		t.Fatalf("历史版本不存在时脚本应该失败，实际输出:\n%s", out)
	}
	if !strings.Contains(out, "历史版本不存在") {
		t.Errorf("错误文案不对:\n%s", out)
	}
}

// TestRestoreScriptCleansTempOnFailure cp 中途失败时，部署目录里不能留下半截文件，
// 而且脚本必须**失败** —— 清理动作不能把失败吞掉（那会变成「回滚成功」的假象）。
func TestRestoreScriptCleansTempOnFailure(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	dir := t.TempDir()
	hist := filepath.Join(dir, jarHistoryDir)
	if err := os.MkdirAll(hist, 0o755); err != nil {
		t.Fatal(err)
	}
	ver := "app.jar.1700000000"
	if err := os.WriteFile(filepath.Join(hist, ver), []byte("old jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.jar"), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 造一个必定失败的 cp：POSIX 用脚本，Windows 用 .bat（Git Bash 按 PATHEXT 找）。
	fakeBin := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeBin, "cp"), []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeBin, "cp.bat"), []byte("@echo off\r\nexit /b 3\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	full := "PATH=" + shQuote(fakeBin) + ":$PATH\n" + restoreScript("app.jar", ver)
	out, err := runShell(t, sh, dir, full)
	if err == nil {
		t.Fatalf("cp 失败时脚本必须失败，实际输出:\n%s", out)
	}
	ents, rerr := os.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, e := range ents {
		if strings.Contains(e.Name(), "dt-restore-tmp") {
			t.Errorf("失败后还留着临时文件：%s", e.Name())
		}
	}
}

// TestFactsScriptRunsUnderRealShell 真跑一遍实况采集脚本。
//
// Git Bash 上和 Linux 上能拿到的项不一样（没有 /proc、没有 free），
// 所以只断言"脚本能跑、输出能解析"，不断言具体数值。
func TestFactsScriptRunsUnderRealShell(t *testing.T) {
	sh := findShell()
	if sh == "" {
		t.Skip("找不到 POSIX shell，跳过")
	}
	dir := t.TempDir()
	out, err := runShell(t, sh, dir, remoteFactsScript(dir, 8080))
	if err != nil {
		t.Fatalf("实况采集脚本跑挂了: %v\n输出:\n%s", err, out)
	}
	if !strings.Contains(out, factsMarker) {
		t.Errorf("输出里没有实况段的标记:\n%s", out)
	}
	if !strings.Contains(out, portMarker) {
		t.Errorf("输出里没有端口段的标记:\n%s", out)
	}

	facts := parseRemoteFacts(out)
	if facts.Notes == nil {
		t.Errorf("Notes 不能是 nil（序列化成 null，前端会崩）")
	}
	if facts.Hostname == "" {
		t.Errorf("主机名应当拿得到，实际:\n%s", out)
	}
	// 磁盘信息在 Git Bash / Linux 上都能拿到（df 是 POSIX 标准工具）。
	if facts.DiskTotalMB <= 0 {
		t.Errorf("磁盘总量没拿到:\n%s", out)
	}

	pc := parseRemotePort(out, 8080)
	if pc.Port != 8080 {
		t.Errorf("端口 = %d", pc.Port)
	}
}
