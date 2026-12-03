//go:build windows

package deploy

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"deploytool/internal/store"
)

var (
	user32DLL        = syscall.NewLazyDLL("user32.dll")
	procEnumWindows  = user32DLL.NewProc("EnumWindows")
	procIsWinVisible = user32DLL.NewProc("IsWindowVisible")
)

const (
	createNoWindow   = 0x08000000
	createNewConsole = 0x00000010
)

// visibleWindows 快照当前所有可见的顶层窗口。
//
// 注意：Windows 10+ 里，可见控制台窗口属于 conhost.exe 进程，而不是 cmd.exe
// 本身，所以不能按子进程 PID 找——只能用「启动前后差集」来判断有没有新窗口冒出来。
func visibleWindows() map[uintptr]bool {
	out := map[uintptr]bool{}
	cb := syscall.NewCallback(func(h uintptr, p uintptr) uintptr {
		vis, _, _ := procIsWinVisible.Call(h)
		if vis != 0 {
			out[h] = true
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return out
}

// watchNewWindows 在子进程存活期间观察新出现的可见窗口，返回数量。
func watchNewWindows(before map[uintptr]bool, dur time.Duration) int {
	seen := map[uintptr]bool{}
	deadline := time.Now().Add(dur)
	for time.Now().Before(deadline) {
		for h := range visibleWindows() {
			if !before[h] {
				seen[h] = true
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return len(seen)
}

// fakeMavenHome 造一个假的 Maven 目录，里面放一个会睡 6 秒的 mvn.cmd。
func fakeMavenHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "@echo off\r\nping -n 7 127.0.0.1 > nul\r\n"
	if err := os.WriteFile(filepath.Join(bin, "mvn.cmd"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestMavenCmdDoesNotOpenConsoleWindow 验证 Maven 打包期间不会弹出 cmd 黑框。
//
// 背景：exe 是 GUI 子系统进程（自身无控制台），子进程默认会另开一个可见的
// 控制台窗口。必须显式设置 CREATE_NO_WINDOW。
func TestMavenCmdDoesNotOpenConsoleWindow(t *testing.T) {
	home := fakeMavenHome(t)
	cmd, err := buildMavenCmd(context.Background(), store.Settings{MavenHome: home}, "")
	if err != nil {
		t.Fatal(err)
	}

	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr 为空：子进程会弹出控制台窗口")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow 未开启")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Errorf("CREATE_NO_WINDOW 未设置 (flags=0x%X)", cmd.SysProcAttr.CreationFlags)
	}

	before := visibleWindows()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	if peak := watchNewWindows(before, 3*time.Second); peak != 0 {
		t.Fatalf("Maven 打包期间弹出了 %d 个可见窗口（期望 0）", peak)
	}
	t.Log("Maven 打包期间没有出现任何可见窗口")
}

// TestVisibleWindowDetectionWorks 是反向对照：故意让子进程分配一个新控制台，
// 证明上面的检测手段确实能发现窗口（否则上面的用例等于没测）。
func TestVisibleWindowDetectionWorks(t *testing.T) {
	home := fakeMavenHome(t)
	cmd, err := buildMavenCmd(context.Background(), store.Settings{MavenHome: home}, "")
	if err != nil {
		t.Fatal(err)
	}
	// 故意去掉 HideWindow，只留 CREATE_NEW_CONSOLE：让子进程分配一个**可见**的新控制台。
// （HideWindow 会以 SW_HIDE 创建控制台窗口，那样照样看不见，起不到对照作用。）
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewConsole,
	}
	before := visibleWindows()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	if peak := watchNewWindows(before, 3*time.Second); peak == 0 {
		t.Fatal("检测失效：分配了新控制台也没发现窗口，这个用例不能证明修复有效")
	}
	t.Log("反向对照通过：分配新控制台时确实能检测到窗口")
}
