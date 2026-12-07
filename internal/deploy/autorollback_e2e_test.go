package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deploytool/internal/fakeserver"
	"deploytool/internal/sshx"
	"deploytool/internal/store"
)

// buildAutoRollbackFixture 搭一个"远端已经有旧 jar、本地有新 jar"的现场。
//
// 返回：远端目录（本地路径）、本地工程目录、假服务器。
func buildAutoRollbackFixture(t *testing.T) (remoteDir, projectDir string, fr *fakeserver.Server) {
	t.Helper()

	root := t.TempDir()
	remoteDir = filepath.Join(root, "app")
	if err := os.MkdirAll(remoteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 远端已经在跑的那个 jar —— 自动回滚要换回的就是它。
	if err := os.WriteFile(filepath.Join(remoteDir, "app.jar"), []byte("old jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 历史目录先建好（真机上 archive 脚本会 mkdir，假服务器不会跑 shell）。
	if err := os.MkdirAll(filepath.Join(remoteDir, jarHistoryDir), 0o755); err != nil {
		t.Fatal(err)
	}

	// 本地工程目录：预检要看到 pom.xml，「定位 Jar」要在 target/ 里找到 jar。
	projectDir = filepath.Join(root, "proj")
	if err := os.MkdirAll(filepath.Join(projectDir, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "pom.xml"), []byte("<project/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "target", "app.jar"), []byte("new jar"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, err := fakeserver.Start(root, 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	return remoteDir, projectDir, srv
}

// TestAutoRollbackOnProbeFailure 探活失败时，部署要自动把远端换回备份版本。
//
// 这是自动回滚的整条链路：
//
//	上传 → 备份 → 启动 → 探活失败 → 换回备份版本 → 重新启动 → 再探一次
//
// 走的还是真的 SSH + SFTP（进程内的假服务器），
// 只是探活脚本在假服务器上必然答不出"应用起来了"。
func TestAutoRollbackOnProbeFailure(t *testing.T) {
	remoteDir, projectDir, fr := buildAutoRollbackFixture(t)
	defer fr.Close()

	var logs []string
	opt := Options{
		App: store.App{
			ID: 1, ServerID: 1, Name: "自动回滚测试",
			JarName: "app.jar", ShName: "", ScriptArgs: "",
			ServerPath:       fakeserver.RemotePath(remoteDir),
			LocalProjectPath: projectDir,
			ProbeEnabled:     true, ProbePort: 8080, ProbeTimeoutSec: 5,
			IP: "127.0.0.1", Port: fr.Port(), Username: fakeUser,
		},
		Auth:     sshx.Auth{Password: fakePass},
		Settings: store.Settings{AutoRollback: true},
		Mode:     ModeUpload,
		Log: func(level, text string) {
			logs = append(logs, level+"|"+text)
		},
		Progress: func(int, string) {},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	res := Run(ctx, opt)

	if res.OK {
		t.Fatalf("探活必然失败（假服务器上没有真应用），部署不该成功：%v", res.Err)
	}
	if !res.RolledBack {
		t.Errorf("探活失败后应当自动回滚，但 RolledBack=false\n日志：\n%s", strings.Join(logs, "\n"))
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "自动回滚") {
		t.Errorf("日志里应当出现「自动回滚」\n日志：\n%s", joined)
	}
	// 远端那条命令必须真的执行过（换回历史版本 → mv 回原位）。
	ranRestore := false
	for _, cmd := range fr.Executed() {
		if strings.Contains(cmd, "dt-restore-tmp") {
			ranRestore = true
			break
		}
	}
	if !ranRestore {
		t.Errorf("远端没有执行过回滚命令\n执行过的命令：\n%s", strings.Join(fr.Executed(), "\n---\n"))
	}
	// 回滚后要记下「当前跑的是哪一版」。
	marker := filepath.Join(remoteDir, jarHistoryDir, jarHistoryCurrent)
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Errorf("回滚后没写当前版本标记: %v", err)
	} else if strings.TrimSpace(string(b)) == "" {
		t.Errorf("当前版本标记是空的")
	}
}

// TestAutoRollbackDisabledByDefault 默认不许自动回滚。
//
// 开了这个开关就等于让程序在用户不知情的情况下改线上 jar 和重启进程 ——
// 默认必须是关的。
func TestAutoRollbackDisabledByDefault(t *testing.T) {
	remoteDir, projectDir, fr := buildAutoRollbackFixture(t)
	defer fr.Close()

	var logs []string
	opt := Options{
		App: store.App{
			ID: 1, ServerID: 1, Name: "自动回滚测试",
			JarName:          "app.jar",
			ServerPath:       fakeserver.RemotePath(remoteDir),
			LocalProjectPath: projectDir,
			ProbeEnabled:     true, ProbePort: 8080, ProbeTimeoutSec: 5,
			IP: "127.0.0.1", Port: fr.Port(), Username: fakeUser,
		},
		Auth:     sshx.Auth{Password: fakePass},
		Settings: store.Settings{AutoRollback: false},
		Mode:     ModeUpload,
		Log: func(level, text string) {
			logs = append(logs, level+"|"+text)
		},
		Progress: func(int, string) {},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	res := Run(ctx, opt)

	if res.OK {
		t.Fatalf("探活必然失败，部署不该成功")
	}
	if res.RolledBack {
		t.Errorf("默认不许自动回滚，但 RolledBack=true")
	}
	for _, cmd := range fr.Executed() {
		if strings.Contains(cmd, "dt-restore-tmp") {
			t.Errorf("没开开关却执行了回滚命令：%q", cmd)
		}
	}
}
