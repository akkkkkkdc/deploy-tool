//go:build windows

package wintask

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

var (
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procCreateDesktopW   = user32.NewProc("CreateDesktopW")
	procCloseDesktop     = user32.NewProc("CloseDesktop")
	procSetThreadDesktop = user32.NewProc("SetThreadDesktop")
	procGetThreadDesktop = user32.NewProc("GetThreadDesktop")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procSendMessageW     = user32.NewProc("SendMessageW")
	procLoadIconW        = user32.NewProc("LoadIconW")
	procGetModuleHandle  = syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

// wndClassEx 对应 Win32 的 WNDCLASSEX。
type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSmall  uintptr
}

const (
	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	csHRedraw          = 0x0002
	csVRedraw          = 0x0001

	// 只用来**读**窗口图标，断言"我们没动过它"。
	wmGetIcon = 0x007F
	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1

	idiApplication = 32512
)

// onPrivateDesktop 把当前线程切到一个私有桌面上跑 fn。
//
// 窗口建在私有桌面上，所以它虽然是"可见窗口"（FlashWindowEx 只对可见窗口生效），
// 但用户的屏幕上不会出现任何东西，鼠标也不会被碰。
//
// 必须锁线程：SetThreadDesktop 只对当前线程生效，Go 的 goroutine 会在线程间迁移，
// 不锁住的话后面的 FindWindowW 可能跑到默认桌面上去，就找不到窗口了。
func onPrivateDesktop(t *testing.T, fn func()) {
	t.Helper()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	orig, _, _ := procGetThreadDesktop.Call()
	// 注意：GetThreadDesktop 返回的句柄**不是我们拥有的**，不能 CloseDesktop
	// （MSDN 明确说了），关掉之后句柄就失效了。

	deskName := fmt.Sprintf("wintask_test_%d", os.Getpid())
	deskPtr, err := syscall.UTF16PtrFromString(deskName)
	if err != nil {
		t.Fatal(err)
	}
	desk, _, err := procCreateDesktopW.Call(uintptr(unsafe.Pointer(deskPtr)), 0, 0, 0, 0x10000000, 0)
	if desk == 0 {
		t.Fatalf("CreateDesktopW 失败: %v", err)
	}
	// 注销顺序（LIFO）：先切回原桌面，再关掉私有桌面 —— 反过来会把
	// 线程留在一个已经被销毁的桌面上。
	defer procCloseDesktop.Call(desk)

	if ok, _, e := procSetThreadDesktop.Call(desk); ok == 0 {
		t.Fatalf("SetThreadDesktop 失败: %v", e)
	}
	defer procSetThreadDesktop.Call(orig)

	fn()
}

// makeTestWindow 造一个真实的顶层窗口（可见，但在私有桌面上）。
func makeTestWindow(t *testing.T) (hwnd uintptr, className string) {
	t.Helper()

	className = fmt.Sprintf("DeployToolWindow_Test_%d", os.Getpid())
	classPtr, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		t.Fatal(err)
	}

	instance, _, _ := procGetModuleHandle.Call(0)
	wc := wndClassEx{
		Size:      uint32(unsafe.Sizeof(wndClassEx{})),
		Style:     csHRedraw | csVRedraw,
		WndProc:   procDefWindowProcW.Addr(),
		Instance:  instance,
		ClassName: classPtr,
	}
	// 注册失败通常意味着类名已存在（同一进程内重复调用），可以忽略。
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ = procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classPtr)),
		0,
		wsOverlappedWindow|wsVisible,
		0, 0, 200, 100,
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW 失败: %v", syscall.GetLastError())
	}
	return hwnd, className
}

// giveWindowAnIcon 给窗口显式设上大小图标，模拟 Wails 设好的程序图标。
func giveWindowAnIcon(t *testing.T, hwnd uintptr) (big, small uintptr) {
	t.Helper()

	appIcon, _, _ := procLoadIconW.Call(0, idiApplication)
	if appIcon == 0 {
		t.Fatal("LoadIconW 拿不到系统图标")
	}
	procSendMessageW.Call(hwnd, wmSetIcon, iconBig, appIcon)
	procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, appIcon)

	big, _, _ = procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0)
	small, _, _ = procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0)
	if big == 0 || small == 0 {
		t.Fatalf("测试前提不成立：图标没设上（big=%x small=%x）", big, small)
	}
	return big, small
}

func iconNow(hwnd uintptr) (big, small uintptr) {
	big, _, _ = procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0)
	small, _, _ = procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0)
	return
}

// TestNotifyOnlyFlashes 部署有结果时**只能闪，不能碰窗口图标**。
//
// 回归的是用户实机遇到的坑：以前 Notify 会把图标换成绿勾 / 红叉，
// 等用户点开窗口再换回去，而"换回去"实机上不可靠，
// 图标就永久挂在任务栏和标题栏上。现在彻底不碰图标。
func TestNotifyOnlyFlashes(t *testing.T) {
	onPrivateDesktop(t, func() {
		hwnd, className := makeTestWindow(t)
		defer procDestroyWindow.Call(hwnd)

		wantBig, wantSmall := giveWindowAnIcon(t, hwnd)

		if err := Notify(className, StateSuccess); err != nil {
			t.Fatalf("Notify 失败: %v", err)
		}
		defer stopWatch(hwnd)

		if !watching(hwnd) {
			t.Fatal("Notify 之后没有监视器在跑 —— 闪烁不会被收掉")
		}
		big, small := iconNow(hwnd)
		if big != wantBig || small != wantSmall {
			t.Fatalf("Notify 动了窗口图标（big=%x small=%x，期望 big=%x small=%x）",
				big, small, wantBig, wantSmall)
		}
	})
}

// TestAckStopsWatch 前端触发的 Ack 必须把闪烁监视收掉，且同样不动图标。
func TestAckStopsWatch(t *testing.T) {
	onPrivateDesktop(t, func() {
		hwnd, className := makeTestWindow(t)
		defer procDestroyWindow.Call(hwnd)

		wantBig, wantSmall := giveWindowAnIcon(t, hwnd)

		if err := Notify(className, StateFailed); err != nil {
			t.Fatalf("Notify 失败: %v", err)
		}
		if err := Ack(className); err != nil {
			t.Fatalf("Ack 失败: %v", err)
		}
		if watching(hwnd) {
			t.Fatal("Ack 之后监视器还在跑")
		}
		big, small := iconNow(hwnd)
		if big != wantBig || small != wantSmall {
			t.Fatalf("Ack 动了窗口图标（big=%x small=%x，期望 big=%x small=%x）",
				big, small, wantBig, wantSmall)
		}

		// 幂等：没在闪的时候再 Ack 一次不报错。
		if err := Ack(className); err != nil {
			t.Fatalf("第二次 Ack 失败: %v", err)
		}
	})
}

// TestResetKeepsIcon 部署开始时的 Reset 不许动图标。
func TestResetKeepsIcon(t *testing.T) {
	onPrivateDesktop(t, func() {
		hwnd, className := makeTestWindow(t)
		defer procDestroyWindow.Call(hwnd)

		wantBig, wantSmall := giveWindowAnIcon(t, hwnd)

		Reset(className)

		big, small := iconNow(hwnd)
		if big != wantBig || small != wantSmall {
			t.Fatalf("Reset 动了窗口图标（big=%x small=%x，期望 big=%x small=%x）",
				big, small, wantBig, wantSmall)
		}
	})
}

// TestNotifyIdleDoesNotFlash 取消 / 无结果时不该闪。
func TestNotifyIdleDoesNotFlash(t *testing.T) {
	onPrivateDesktop(t, func() {
		hwnd, className := makeTestWindow(t)
		defer procDestroyWindow.Call(hwnd)

		if err := Notify(className, StateIdle); err != nil {
			t.Fatalf("Notify(StateIdle) 失败: %v", err)
		}
		if watching(hwnd) {
			t.Fatal("StateIdle 不该起监视器")
		}
	})
}

// TestAckRejectsMissingWindow 找不到窗口时 Ack 必须报错，不能静默通过。
func TestAckRejectsMissingWindow(t *testing.T) {
	if err := Ack("这个类名根本不存在_" + fmt.Sprint(os.Getpid())); err == nil {
		t.Fatal("Ack 对不存在的窗口应该报错")
	}
}
