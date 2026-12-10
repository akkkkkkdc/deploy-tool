//go:build windows

package deploy

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"deploytool/internal/store"
)

var (
	user32DLL        = syscall.NewLazyDLL("user32.dll")
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procEnumWindows  = user32DLL.NewProc("EnumWindows")
	procIsWinVisible = user32DLL.NewProc("IsWindowVisible")
	procWinOwnerPID  = user32DLL.NewProc("GetWindowThreadProcessId")
	procToolhelp     = kernel32DLL.NewProc("CreateToolhelp32Snapshot")
	procProc32First  = kernel32DLL.NewProc("Process32First")
	procProc32Next   = kernel32DLL.NewProc("Process32Next")
	procCloseHandle  = kernel32DLL.NewProc("CloseHandle")
)

const (
	createNoWindow   = 0x08000000
	createNewConsole = 0x00000010
	th32csSnapProc   = 0x00000002
	invalidHandle    = ^uintptr(0)
)

// processEntry32 对应 Win32 的 PROCESSENTRY32（x64 布局，共 568 字节）。
type processEntry32 struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	_               uint32 // x64 下 ULONG_PTR 前的对齐填充
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriorityClass   int32
	Flags           uint32
	ExeFile         [260]uint16
}

// visibleWindowOwners 快照当前所有可见顶层窗口，返回 窗口句柄 → 拥有它的进程 PID。
func visibleWindowOwners() map[uintptr]uint32 {
	out := map[uintptr]uint32{}
	cb := syscall.NewCallback(func(h uintptr, p uintptr) uintptr {
		vis, _, _ := procIsWinVisible.Call(h)
		if vis != 0 {
			var pid uint32
			procWinOwnerPID.Call(h, uintptr(unsafe.Pointer(&pid)))
			out[h] = pid
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return out
}

// processParents 返回 PID → 父 PID 的映射。
func processParents() map[uint32]uint32 {
	out := map[uint32]uint32{}
	snap, _, _ := procToolhelp.Call(th32csSnapProc, 0)
	if snap == 0 || snap == invalidHandle {
		return out
	}
	defer procCloseHandle.Call(snap)

	var pe processEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	ok, _, _ := procProc32First.Call(snap, uintptr(unsafe.Pointer(&pe)))
	for ok != 0 {
		out[pe.ProcessID] = pe.ParentProcessID
		ok, _, _ = procProc32Next.Call(snap, uintptr(unsafe.Pointer(&pe)))
	}
	return out
}

// isDescendantOf pid 是不是 ancestor 的后代（自己也算）。
func isDescendantOf(pid, ancestor uint32, parents map[uint32]uint32) bool {
	for i := 0; i < 32 && pid != 0; i++ {
		if pid == ancestor {
			return true
		}
		p, ok := parents[pid]
		if !ok {
			return false
		}
		pid = p
	}
	return false
}

// watchChildWindows 观察 dur 内出现的、**属于 childPID 子进程树**的可见窗口数量。
//
// 关键：不能只看「有没有新窗口」—— 那会把同一台机器上别人弹的东西
// （通知、别的程序）也算进来，机器一有人用这个用例就随机失败。
// 必须按窗口的归属进程判断：Windows 10+ 里控制台窗口属于 conhost.exe，
// 它是 cmd.exe 的子进程，所以要沿进程树往上找。
func watchChildWindows(before map[uintptr]uint32, childPID uint32, dur time.Duration) int {
	seen := map[uintptr]bool{}
	parents := processParents()
	deadline := time.Now().Add(dur)
	for time.Now().Before(deadline) {
		for h, owner := range visibleWindowOwners() {
			if _, existed := before[h]; existed {
				continue
			}
			if isDescendantOf(owner, childPID, parents) {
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

// consoleWindowsDetectable 这台机器上**能不能观察到**新分配的可见控制台窗口。
//
// 为什么必须先探测：
//
// GitHub Actions 的 Windows runner 没有交互桌面 —— 新分配的控制台窗口
// 既不「可见」，也不在 EnumWindows 的枚举范围里。这种环境里：
//   - 反向对照用例必然失败（它要求必须看得到窗口）→ 把发版流水线整条卡死；
//   - 正向用例必然「通过」（它断言 0 个窗口）→ 那是假绿，什么也证明不了。
//
// 所以这种环境下两个用例都该跳过，而不是一个红一个绿。
//
// 只探测一次：两个用例共用同一个结论，省掉重复等待。
var (
	consoleDetectOnce sync.Once
	consoleDetectOK   bool
)

// consoleWindowsDetectable 探测结果缓存起来，第二次调用直接复用。
func consoleWindowsDetectable(t *testing.T) bool {
	t.Helper()
	consoleDetectOnce.Do(func() {
		consoleDetectOK = probeConsoleWindows(t)
	})
	return consoleDetectOK
}

// probeConsoleWindows 故意让子进程分配一个新控制台，看能不能观察到它。
//
// 观察不到就说明这台机器没有交互桌面（CI runner 就是这样）。
func probeConsoleWindows(t *testing.T) bool {
	t.Helper()
	home := fakeMavenHome(t)
	cmd, err := buildMavenCmd(context.Background(), store.Settings{MavenHome: home}, "")
	if err != nil {
		return false
	}
	// 故意去掉 HideWindow，只留 CREATE_NEW_CONSOLE：让子进程分配一个**可见**的新控制台。
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewConsole,
	}
	before := visibleWindowOwners()
	if err := cmd.Start(); err != nil {
		return false
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	return watchChildWindows(before, uint32(cmd.Process.Pid), 3*time.Second) > 0
}

// TestMavenCmdDoesNotOpenConsoleWindow 验证 Maven 打包期间不会弹出 cmd 黑框。
//
// 背景：exe 是 GUI 子系统进程（自身无控制台），子进程默认会另开一个可见的
// 控制台窗口。必须显式设置 CREATE_NO_WINDOW。
func TestMavenCmdDoesNotOpenConsoleWindow(t *testing.T) {
	// 这台机器根本观察不到可见窗口的话，这个用例必然通过 —— 那是假绿，
	// 证明不了任何东西。跳过比假绿好。
	if !consoleWindowsDetectable(t) {
		t.Skip("这台机器观察不到新分配的可见控制台窗口（没有交互桌面），本用例在这里证明不了任何事")
	}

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

	before := visibleWindowOwners()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	if peak := watchChildWindows(before, uint32(cmd.Process.Pid), 3*time.Second); peak != 0 {
		t.Fatalf("Maven 打包期间弹出了 %d 个属于它的可见窗口（期望 0）", peak)
	}
	t.Log("Maven 打包期间没有出现任何属于它的可见窗口")
}

// TestVisibleWindowDetectionWorks 是反向对照：故意让子进程分配一个新控制台，
// 证明上面的检测手段确实能发现窗口（否则上面的用例等于没测）。
func TestVisibleWindowDetectionWorks(t *testing.T) {
	// 观察不到可见窗口的环境（CI runner）里，这个用例只会恒定失败 ——
	// 12-07 和 12-09 各把发版流水线卡死过一次。跳过，别挡着别人发版。
	if !consoleWindowsDetectable(t) {
		t.Skip("这台机器观察不到新分配的可见控制台窗口（没有交互桌面），反向对照在这里没法成立")
	}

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
	before := visibleWindowOwners()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	if peak := watchChildWindows(before, uint32(cmd.Process.Pid), 3*time.Second); peak == 0 {
		t.Fatal("检测失效：分配了新控制台也没发现窗口，这个用例不能证明修复有效")
	}
	t.Log("反向对照通过：分配新控制台时确实能检测到窗口")
}
