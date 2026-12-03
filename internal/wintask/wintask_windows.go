//go:build windows

package wintask

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32                = syscall.NewLazyDLL("user32.dll")
	procFindWindowW       = user32.NewProc("FindWindowW")
	procFlashWindowEx     = user32.NewProc("FlashWindowEx")
	procSendMessageW      = user32.NewProc("SendMessageW")
	procLoadImageW        = user32.NewProc("LoadImageW")
	procDestroyIcon       = user32.NewProc("DestroyIcon")
	procGetForegroundWin  = user32.NewProc("GetForegroundWindow")
	procIsWindow          = user32.NewProc("IsWindow")
)

const (
	// flashwStop 停止闪烁，系统把窗口恢复到原始状态。
	flashwStop = 0x00000000
	// flashwCaption 只闪标题栏。
	flashwCaption = 0x00000001
	// flashwTray 只闪任务栏按钮。
	flashwTray = 0x00000002
	// flashwAll 标题栏和任务栏都闪。
	flashwAll = 0x00000003
	// flashwTimer 一直闪，直到用 FLASHW_STOP 停掉。
	flashwTimer = 0x00000004
	// flashwTimerNoFg 一直闪，直到窗口进入前台。
	//
	// 这正是我们要的："有未读结果"，用户点开窗口就自动停。
	flashwTimerNoFg = 0x0000000C

	// iconSmall / iconBig 是 WM_SETICON 的 wParam 取值。
	iconSmall = 0
	iconBig   = 1

	wmGetIcon = 0x007F
	wmSetIcon = 0x0080

	// imageIcon 是 LoadImage 的 uType。
	imageIcon = 1
	// lrLoadFromFile 让 LoadImage 从文件读。
	lrLoadFromFile = 0x00000010
	// lrDefaultSize 用图标自带的尺寸。
	lrDefaultSize = 0x00000040
)

var errNoIcon = errors.New("没有对应的状态图标")

// flashWindowInfo 对应 Win32 的 FLASHWINFO。
//
// 注意窗口句柄在结构体里面 —— FlashWindowEx 只收这一个参数：
//
//	BOOL FlashWindowEx([in] PFLASHWINFO pfwi);
//
// 之前按"FlashWindowEx(hwnd, pwfi)"两参数调用，等于把 hwnd 当成结构体指针，
// API 直接读飞了、返回 FALSE。
//
// 字段里的空白是 4 字节对齐填充：HWND 在 64 位上按 8 字节对齐，
// 所以 dwFlags 从偏移 16 开始，整个结构体 32 字节。
type flashWindowInfo struct {
	Size uint32
	_    uint32
	Hwnd uintptr

	Flags   uint32
	Count   uint32
	Timeout uint32
}

// 图标句柄 bookkeeping。
//
// 窗口图标是"借"来的：原始图标属于 wails / 系统，不能销毁；
// 我们自己创建的可以随时销毁，否则每次部署都泄漏一个 GDI 对象。
//
// 大图标和小图标要分开记：
// Wails 只给窗口单独设了**小图标**（应用自己的图标），
// 大图标是窗口类的（系统通用图标）—— 所以大图标取回来通常是 0。
// 恢复时必须两个都还原，否则标题栏的应用图标会被清掉。
type windowIcons struct {
	big   uintptr
	small uintptr
}

var (
	iconMu sync.Mutex
	// origIcons 记下每个窗口**原始**的大小图标句柄，恢复时用。
	origIcons = map[uintptr]windowIcons{}
	// curIcons 记下每个窗口**当前**那个我们自己创建的图标句柄。
	curIcons = map[uintptr]uintptr{}
)

// 闪烁监视器 bookkeeping：每个窗口最多一个在跑。
var (
	watchMu sync.Mutex
	watchers = map[uintptr]chan struct{}{}
)

// Notify 按部署结果更新任务栏图标并闪烁。
//
// className 是窗口类名（项目里带 PID，唯一）。
//
// 行为：
//   - 换成状态图标（绿勾 / 红叉）；
//   - 任务栏按钮开始闪烁，一直闪到窗口被点开（FLASHW_TIMERNOFG）。
//
// 图标颜色会一直保留到下次部署开始（Reset 恢复原图标），
// 这样"上次部署到底成没成"在任务栏上随时能看见。
func Notify(className string, st State) error {
	if st == StateIdle {
		Reset(className)
		return nil
	}
	hwnd, err := findWindow(className)
	if err != nil {
		return err
	}
	if err := applyIcon(hwnd, st); err != nil {
		return err
	}
	startFlash(hwnd)
	watchForeground(hwnd)
	return nil
}

// Reset 恢复原始图标并停止闪烁。
//
// 部署开始时调用：把上次的结果清掉，图标回到应用自己的样子。
func Reset(className string) {
	hwnd, err := findWindow(className)
	if err != nil {
		return
	}
	stopWatch(hwnd)
	stopFlash(hwnd)
	restoreIcon(hwnd)
}

// findWindow 按类名找主窗口。
//
// 类名带 PID（见 main.go 的 windowClassName），所以不会匹配到
// 上一个还没销毁的同名窗口。
func findWindow(className string) (uintptr, error) {
	if className == "" {
		return 0, errors.New("窗口类名为空")
	}
	p, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		return 0, err
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(p)), 0)
	if hwnd == 0 {
		return 0, fmt.Errorf("找不到窗口（类名 %s）", className)
	}
	return hwnd, nil
}

// applyIcon 给窗口换上状态图标。
func applyIcon(hwnd uintptr, st State) error {
	data, err := buildIcon(st)
	if err != nil {
		return err
	}
	hicon, err := iconFromBytes(data)
	if err != nil {
		return err
	}
	if hicon == 0 {
		return errors.New("创建图标失败")
	}

	iconMu.Lock()
	// 第一次动这个窗口时，先把原始图标存下来（恢复时要用）。
	if _, ok := origIcons[hwnd]; !ok {
		big, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0)
		small, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0)
		origIcons[hwnd] = windowIcons{big: big, small: small}
	}
	// 上一次我们创建的图标可以销毁了。
	if old, ok := curIcons[hwnd]; ok && old != 0 {
		procDestroyIcon.Call(old)
	}
	curIcons[hwnd] = hicon
	iconMu.Unlock()

	// 大图标给标题栏和任务栏，小图标给标题栏的小尺寸显示。
	procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hicon)
	procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hicon)
	return nil
}

// restoreIcon 把窗口图标换回原来的那个。
func restoreIcon(hwnd uintptr) {
	iconMu.Lock()
	orig := origIcons[hwnd]
	cur := curIcons[hwnd]
	delete(curIcons, hwnd)
	delete(origIcons, hwnd)
	iconMu.Unlock()

	// 原来可能是 0（比如大图标走的是窗口类的）。
	// 这时也要发 WM_SETICON(0) —— 它表示"去掉窗口自己这个图标"，
	// 于是又回到窗口类的图标，跟原始状态一致。
	procSendMessageW.Call(hwnd, wmSetIcon, iconBig, orig.big)
	procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, orig.small)
	// 我们自己创建的图标必须在窗口不再引用它之后才能销毁。
	if cur != 0 {
		procDestroyIcon.Call(cur)
	}
}

// iconFromBytes 把 ICO 字节变成一个 HICON。
//
// 走 LoadImage 而不是 CreateIconFromResourceEx：
// 后者要求资源内存是 GMEM_MOVEABLE 分配的，绕不开 unsafe.Pointer；
// 而 LoadImage 直接吃文件 —— 它是系统的图标加载器，
// ICO 里内嵌 PNG（Vista+）也是它原生支持的格式
// （CreateIconFromResourceEx 实测不支持，会直接返回 0）。
//
// 图标数据在 LoadImage 返回时就已经进内存了，临时文件可以立刻删掉。
func iconFromBytes(data []byte) (uintptr, error) {
	f, err := os.CreateTemp("", "deploytool-*.ico")
	if err != nil {
		return 0, err
	}
	name := f.Name()
	defer os.Remove(name)

	if _, err := f.Write(data); err != nil {
		f.Close()
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}

	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	hicon, _, _ := procLoadImageW.Call(
		0, uintptr(unsafe.Pointer(p)), imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize)
	if hicon == 0 {
		return 0, errors.New("LoadImage 加载图标失败")
	}
	return hicon, nil
}

// startFlash 让任务栏按钮开始闪烁，一直闪到窗口被点开。
//
// 注意：FlashWindowEx 的返回值**不是成功标志** ——
// 它返回的是"调用前窗口是不是激活状态"。后台窗口返回 0 是正常现象，
// 所以这里不拿返回值判断成败。
func startFlash(hwnd uintptr) {
	fi := flashWindowInfo{
		Size:  uint32(unsafe.Sizeof(flashWindowInfo{})),
		Hwnd:  hwnd,
		Flags: flashwTray | flashwTimerNoFg,
	}
	procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
}

// stopFlash 停止闪烁。
func stopFlash(hwnd uintptr) {
	fi := flashWindowInfo{
		Size: uint32(unsafe.Sizeof(flashWindowInfo{})),
		Hwnd: hwnd,
		Flags: flashwStop,
	}
	procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
}

// watchForeground 盯着窗口什么时候被点到前台，一到就停闪。
//
// FLASHW_TIMERNOFG 理论上系统自己就会停，但不同 Windows 版本表现不完全一致，
// 而且窗口在前台时这个标志可能压根没真的闪起来。
// 这里自己轮询确认一次，保证"点开窗口 → 不再闪"这条一定成立。
//
// 只停闪，不动图标颜色 —— 颜色代表"上次部署结果"，要留到下次部署开始才清。
func watchForeground(hwnd uintptr) {
	watchMu.Lock()
	if ch, ok := watchers[hwnd]; ok {
		close(ch) // 取消上一轮监视
	}
	ch := make(chan struct{})
	watchers[hwnd] = ch
	watchMu.Unlock()

	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ch:
				return
			case <-ticker.C:
				alive, _, _ := procIsWindow.Call(hwnd)
				if alive == 0 {
					// 窗口没了，监视结束（图标句柄随窗口一起没了）。
					watchMu.Lock()
					if watchers[hwnd] == ch {
						delete(watchers, hwnd)
					}
					watchMu.Unlock()
					return
				}
				fg, _, _ := procGetForegroundWin.Call()
				if fg == hwnd {
					stopFlash(hwnd)
					watchMu.Lock()
					if watchers[hwnd] == ch {
						delete(watchers, hwnd)
					}
					watchMu.Unlock()
					return
				}
			}
		}
	}()
}

// stopWatch 停掉某个窗口的闪烁监视。
func stopWatch(hwnd uintptr) {
	watchMu.Lock()
	if ch, ok := watchers[hwnd]; ok {
		close(ch)
		delete(watchers, hwnd)
	}
	watchMu.Unlock()
}
