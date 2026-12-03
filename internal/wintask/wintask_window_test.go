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
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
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
	csHRedraw         = 0x0002
	csVRedraw         = 0x0001
)

// TestNotifyOnRealWindow 在真实窗口上跑完整链路。
//
// 窗口建在**私有桌面**上（CreateDesktop + SetThreadDesktop），
// 所以它虽然是"可见窗口"（FlashWindowEx 只对可见窗口生效），
// 但用户的屏幕上不会出现任何东西，鼠标也不会被碰。
//
// 覆盖三件事：
//  1. Notify 能按类名找到窗口（和 app.go 里用的一模一样的用法）；
//  2. 换上的图标，Windows 自己读回来确实是绿勾 / 红叉；
//  3. Reset 之后窗口图标回到原样（这里原始是 0 ——
//     Wails 只单独设了小图标，大图标走窗口类）。
func TestNotifyOnRealWindow(t *testing.T) {
	// 锁线程：SetThreadDesktop 只对当前线程生效，
	// Go 的 goroutine 会在线程间迁移，不锁住的话后面的 FindWindowW
	// 可能跑到默认桌面上去，就找不到窗口了。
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
	// 切回原桌面，别影响同包其它测试。
	defer procSetThreadDesktop.Call(orig)

	hwnd, className := makeTestWindow(t)
	defer procDestroyWindow.Call(hwnd)

	// 原始状态：两个图标都没单独设过。
	if got, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0); got != 0 {
		t.Fatalf("测试前提不成立：窗口原本就带大图标 (%x)", got)
	}

	for _, tc := range []struct {
		st   State
		want [3]byte
	}{
		{StateSuccess, [3]byte{0x2E, 0xC4, 0x6B}},
		{StateFailed, [3]byte{0xE1, 0x4B, 0x45}},
	} {
		if err := Notify(className, tc.st); err != nil {
			t.Fatalf("%s: Notify 失败: %v", tc.st, err)
		}

		got, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0)
		if got == 0 {
			t.Fatalf("%s: 大图标没换上去", tc.st)
		}
		gotSmall, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0)
		if gotSmall == 0 {
			t.Fatalf("%s: 小图标没换上去", tc.st)
		}

		green, red, white := countIconPixels(t, got)
		if green+red < 200 {
			t.Fatalf("%s: 底色像素太少 (绿=%d 红=%d)，期望是 %v", tc.st, green, red, tc.want)
		}
		if white < 15 {
			t.Fatalf("%s: 符号像素太少 (%d)", tc.st, white)
		}
	}

	// Reset 之后必须回到"没有单独图标"的状态。
	Reset(className)
	if got, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0); got != 0 {
		t.Fatalf("Reset 后大图标没恢复（%x）", got)
	}
	if got, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0); got != 0 {
		t.Fatalf("Reset 后小图标没恢复（%x）", got)
	}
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

// countIconPixels 读一个 HICON 的像素，统计绿底、红底、白色符号的像素数。
func countIconPixels(t *testing.T, hicon uintptr) (green, red, white int) {
	t.Helper()

	var ii iconInfo
	ok, _, _ := procGetIconInfo.Call(hicon, uintptr(unsafe.Pointer(&ii)))
	if ok == 0 {
		t.Fatal("GetIconInfo 失败")
	}
	var bm gdiBitmap
	ok, _, _ = procGetObject.Call(ii.ColorBitmap,
		uintptr(unsafe.Sizeof(bm)), uintptr(unsafe.Pointer(&bm)))
	if ok == 0 {
		t.Fatal("GetObject 失败")
	}
	w, h := int(bm.Width), int(bm.Height)

	dc, _, _ := procCreateCompatibleDC.Call(0)
	defer procDeleteDC.Call(dc)
	old, _, _ := procSelectObject.Call(dc, ii.ColorBitmap)
	defer procSelectObject.Call(dc, old)

	hdr := bitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:    int32(w),
		Height:   -int32(h),
		Planes:   1,
		BitCount: 32,
	}
	buf := make([]byte, w*h*4)
	lines, _, _ := procGetDIBits.Call(
		dc, ii.ColorBitmap, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&hdr)), 0)
	if lines == 0 {
		t.Fatal("GetDIBits 拿不到像素")
	}

	for i := 0; i < w*h; i++ {
		b, g, r := buf[i*4], buf[i*4+1], buf[i*4+2]
		switch {
		case r > 235 && g > 235 && b > 235:
			white++
		case nearColor(r, g, b, 0x2E, 0xC4, 0x6B):
			green++
		case nearColor(r, g, b, 0xE1, 0x4B, 0x45):
			red++
		}
	}
	return green, red, white
}

func nearColor(r, g, b byte, wr, wg, wb byte) bool {
	return absInt(int(r)-int(wr)) < 14 &&
		absInt(int(g)-int(wg)) < 14 &&
		absInt(int(b)-int(wb)) < 14
}
