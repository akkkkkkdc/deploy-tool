//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procFindWindowW      = user32.NewProc("FindWindowW")
	procShowWindow       = user32.NewProc("ShowWindow")
	procSetForegroundWnd = user32.NewProc("SetForegroundWindow")
	procSetFocus         = user32.NewProc("SetFocus")
	procIsWindowVisible  = user32.NewProc("IsWindowVisible")
	procGetWindowRect    = user32.NewProc("GetWindowRect")
	procGetWindowLongPtr = user32.NewProc("GetWindowLongPtrW")
)

const swShow = 5

// gwlStyle 是 GWL_STYLE(-16)。
//
// 必须声明为 int32 变量而不是无类型常量：无类型常量 -16 在转 uintptr 时
// 会被编译器当作常量表达式做可表示性检查，直接报
// "constant -16 overflows uintptr"；写成变量后是运行期截断，合法。
var gwlStyle int32 = -16

type winRect struct {
	Left, Top, Right, Bottom int32
}

// showWindowEarly 在 Wails 创建原生窗口后立刻把它显示出来。
//
// 背景：WebView2 的 Chromium 浏览器进程拉起需要约 600ms（实测，且与页面内容无关，
// 最小 Wails 应用同样耗时），而 Wails 要等 navigationCompleted 之后才 ShowWindow。
// 这段时间用户屏幕上什么都没有，主观感受就是「双击后卡住不动」。
//
// 这里把窗口提前显示出来：此时只有窗口框架，背景画刷是 Wails 已按
// BackgroundColour 设置好的深色（不会出现白屏闪烁），随后 WebView2 就绪后
// 内容会填入同一个窗口。
//
// 注意：窗口类名必须与 options.Windows.WindowClassName 一致，且应带 PID，
// 否则 FindWindowW 可能匹配到上一个尚未销毁的同名窗口。
func showWindowEarly(className string, bgR, bgG, bgB uint8) {
	classNamePtr, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		return
	}

	go func() {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			hwnd, _, _ := procFindWindowW.Call(
				uintptr(unsafe.Pointer(classNamePtr)), 0)
			if hwnd != 0 {
				// 等待窗口位置与尺寸稳定：Wails 依次执行 SetSize 与 WindowCenter，
				// 若提前显示窗口会先出现在默认位置再跳到居中位置。
				waitRectStable(hwnd)
				procShowWindow.Call(hwnd, swShow)
				procSetForegroundWnd.Call(hwnd)
				procSetFocus.Call(hwnd)
				vis, _, _ := procIsWindowVisible.Call(hwnd)
				style, _, _ := procGetWindowLongPtr.Call(hwnd, uintptr(gwlStyle))
				benchLog("提前显示：ShowWindow 完成 IsWindowVisible=%v style=0x%X", vis, style)
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
}

// waitRectStable 等待窗口矩形连续两次采样保持不变（说明布局已定稿）。
func waitRectStable(hwnd uintptr) {
	var last winRect
	stable := 0
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var r winRect
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		w := r.Right - r.Left
		h := r.Bottom - r.Top
		if w > 0 && h > 0 && r == last {
			stable++
			if stable >= 2 {
				return
			}
		} else {
			stable = 0
		}
		last = r
		time.Sleep(12 * time.Millisecond)
	}
}
