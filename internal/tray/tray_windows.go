//go:build windows

package tray

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

// ── Win32 入口 ───────────────────────────────────────────────────────────────

var (
	shell32 = syscall.NewLazyDLL("shell32.dll")
	user32  = syscall.NewLazyDLL("user32.dll")

	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procRegisterClassExW  = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procLoadImageW       = user32.NewProc("LoadImageW")
	procLoadIconW        = user32.NewProc("LoadIconW")
	procCreatePopupMenu  = user32.NewProc("CreatePopupMenu")
	procAppendMenuW      = user32.NewProc("AppendMenuW")
	procTrackPopupMenu   = user32.NewProc("TrackPopupMenu")
	procDestroyMenu      = user32.NewProc("DestroyMenu")
	procSetForegroundWin = user32.NewProc("SetForegroundWindow")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procRegWindowMessage = user32.NewProc("RegisterWindowMessageW")
	procGetModuleHandle  = syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

const (
	// wsPopup 弹出式窗口（没有标题栏）。
	wsPopup = 0x80000000
	// swHide 隐藏窗口。
	swHide = 0

	// imageIcon IMAGE_ICON。
	imageIcon = 1
	// lrLoadFromFile 从文件加载。
	lrLoadFromFile = 0x00000010
	// lrDefaultSize 用系统默认尺寸。
	lrDefaultSize = 0x00000040

	// wmDestroy 窗口销毁。
	wmDestroy = 0x0002
	// wmNull 空消息（TrackPopupMenu 之后必须发一个，否则菜单不消失）。
	wmNull = 0x0000
	// wmApp 应用自定义消息基址。
	wmApp = 0x8000
	// wmLButtonDblClk 左键双击。
	wmLButtonDblClk = 0x0203
	// wmRButtonUp 右键松开。
	wmRButtonUp = 0x0205
	// wmContextMenu 右键菜单。
	wmContextMenu = 0x007B

	// nimAdd 新增图标。
	nimAdd = 0x00000000
	// nimModify 修改图标。
	nimModify = 0x00000001
	// nimDelete 删除图标。
	nimDelete = 0x00000002

	// nifMessage 回调消息有效。
	nifMessage = 0x00000001
	// nifIcon 图标有效。
	nifIcon = 0x00000002
	// nifTip 提示文字有效。
	nifTip = 0x00000004
	// nifInfo 气泡提示有效。
	nifInfo = 0x00000010

	// niiFInfo 普通信息气泡。
	niiFInfo = 0x00000001

	// mfString 普通菜单项。
	mfString = 0x00000000
	// mfSeparator 分隔线。
	mfSeparator = 0x00000800

	// tpmRightButton 右键弹出。
	tpmRightButton = 0x00000002
	// tpmReturnCmd 直接返回选中的菜单项 ID（不发给 WM_COMMAND）。
	tpmReturnCmd = 0x00000100

	// idiApplication 系统默认应用图标。
	idiApplication = 32512
	// idiInformation 系统信息图标。
	idiInformation = 32516
)

// 菜单项 ID。
const (
	cmdShow = 1001
	cmdHistory = 1002
	cmdQuit = 1003
)

// hwndMessage message-only 窗口的父窗口句柄（(HWND)-3）。
const hwndMessage = ^uintptr(2)

// ── 结构体 ───────────────────────────────────────────────────────────────────

// wndClassEx 对应 Win32 的 WNDCLASSEXW。
type wndClassEx struct {
	Size       uint32
	Style      int32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   uintptr
	ClassName  uintptr
	IconSmall  uintptr
}

// msg 对应 Win32 的 MSG。
type msg struct {
	Window    uintptr
	Message   uint32
	WParam    uintptr
	LParam    uintptr
	Time      uint32
	PtX       int32
	PtY       int32
}

// point 对应 Win32 的 POINT。
type point struct {
	X int32
	Y int32
}

// notifyIconData 对应 Win32 的 NOTIFYICONDATAW。
//
// 字段顺序和大小必须跟 C 结构体一致（x64 下 sizeof = 984），
// 不一致的话 Shell_NotifyIconW 会直接失败。
// 结构体大小的断言在 notifyicon_test.go 里。
type notifyIconData struct {
	Size            uint32
	Window          uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUID            [16]byte
	BalloonIcon     uintptr
}

// ── 全局状态 ─────────────────────────────────────────────────────────────────

var (
	stateMu   sync.Mutex
	opts      Options
	hwnd      uintptr
	className string
	iconAdded bool
	// taskbarCreated Explorer 重启后会广播这个消息，
	// 收到时要把托盘图标重新挂上去（否则 Explorer 一重启图标就没了）。
	taskbarCreated uint32
)

// Start 创建托盘图标。
//
// 返回 false 表示没成功（图标没挂上）。调用方必须靠这个返回值决定
// 要不要开 HideWindowOnClose —— 托盘没起来还把窗口隐藏了，
// 用户就再也打不开这个程序了。
func Start(o Options) bool {
	stateMu.Lock()
	opts = o
	stateMu.Unlock()

	// ready 只在"图标挂上"（或"确定挂不上"）时才有值 ——
	// 消息循环是长期运行的，不能等它结束才知道成功没有。
	readyCh := make(chan bool, 1)
	go func() {
		// 窗口消息必须回到创建它的那个线程处理，所以锁死线程。
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		runTray(readyCh)
	}()

	select {
	case ok := <-readyCh:
		return ok
	case <-time.After(3 * time.Second):
		// 3 秒还没起来就当失败（不该发生，当保险）。
		return false
	}
}

// Stop 删除托盘图标（程序退出时调用）。
func Stop() {
	stateMu.Lock()
	defer stateMu.Unlock()
	if !iconAdded || hwnd == 0 {
		return
	}
	nid := notifyIconData{Size: uint32(unsafe.Sizeof(notifyIconData{})), Window: hwnd, ID: 1}
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	iconAdded = false
}

// Notify 弹一个气泡提示（部署结果用）。
//
// 窗口收进托盘时，用户看不到任务栏闪烁，气泡是唯一还能告诉他「跑完了」的办法。
// 气泡可能被系统的通知设置关掉，所以只当锦上添花，失败不报错。
func Notify(title, text string) {
	stateMu.Lock()
	h := hwnd
	added := iconAdded
	stateMu.Unlock()
	if !added || h == 0 {
		return
	}

	nid := notifyIconData{Size: uint32(unsafe.Sizeof(notifyIconData{})), Window: h, ID: 1}
	nid.Flags = nifInfo
	nid.InfoFlags = niiFInfo
	fillUTF16(nid.InfoTitle[:], title)
	fillUTF16(nid.Info[:], text)
	if icon, _, _ := procLoadIconW.Call(0, idiInformation); icon != 0 {
		nid.BalloonIcon = icon
		nid.Flags |= nifIcon
	}
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

// SetTooltip 改托盘图标的悬停提示。
func SetTooltip(text string) {
	stateMu.Lock()
	h := hwnd
	added := iconAdded
	stateMu.Unlock()
	if !added || h == 0 {
		return
	}
	nid := notifyIconData{Size: uint32(unsafe.Sizeof(notifyIconData{})), Window: h, ID: 1}
	nid.Flags = nifTip
	fillUTF16(nid.Tip[:], text)
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

// ── 实现 ─────────────────────────────────────────────────────────────────────

// runTray 在专用线程上建窗口、挂图标、跑消息循环。
func runTray(ready chan bool) {
	stateMu.Lock()
	className = fmt.Sprintf("DeployToolTray_%d", os.Getpid())
	stateMu.Unlock()

	instance, _, _ := procGetModuleHandle.Call(0)
	classNamePtr, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		ready <- false
		return
	}

	wc := wndClassEx{
		Size:      uint32(unsafe.Sizeof(wndClassEx{})),
		Style:     0,
		WndProc:   syscall.NewCallback(trayWndProc),
		Instance:  instance,
		ClassName: uintptr(unsafe.Pointer(classNamePtr)),
	}
	if ret, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); ret == 0 {
		ready <- false
		return
	}

	titlePtr, _ := syscall.UTF16PtrFromString("DeployToolTray")
	h, _, _ := procCreateWindowExW.Call(
		0, // dwExStyle
		uintptr(unsafe.Pointer(classNamePtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		wsPopup,
		0, 0, 0, 0,
		hwndMessage, // message-only：不出现在任务栏、不抢焦点
		0,
		instance,
		0,
	)
	if h == 0 {
		ready <- false
		return
	}

	stateMu.Lock()
	hwnd = h
	stateMu.Unlock()

	if !addIcon(h) {
		ready <- false
		return
	}
	ready <- true

	// Explorer 重启广播 TaskbarCreated，收到就重新挂图标。
	if m, _, _ := procRegWindowMessage.Call(uintptr(unsafe.Pointer(titlePtr))); m != 0 {
		stateMu.Lock()
		taskbarCreated = uint32(m)
		stateMu.Unlock()
	}

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// addIcon 挂托盘图标。
func addIcon(h uintptr) bool {
	icon := loadAppIcon()
	if icon == 0 {
		return false
	}
	nid := notifyIconData{
		Size:            uint32(unsafe.Sizeof(notifyIconData{})),
		Window:          h,
		ID:              1,
		Flags:           nifIcon | nifMessage,
		CallbackMessage: wmApp + 1,
		Icon:            icon,
	}
	stateMu.Lock()
	tip := opts.Tooltip
	stateMu.Unlock()
	if tip == "" {
		tip = "一键部署"
	}
	fillUTF16(nid.Tip[:], tip)

	if ret, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid))); ret == 0 {
		return false
	}
	stateMu.Lock()
	iconAdded = true
	stateMu.Unlock()
	ready.Store(true)
	return true
}

// loadAppIcon 从自己的 exe 里把程序图标抠出来当托盘图标。
//
// 抠不到就退回系统的默认应用图标 —— 托盘图标不能没有。
func loadAppIcon() uintptr {
	if exe, err := os.Executable(); err == nil {
		if p, err := syscall.UTF16PtrFromString(exe); err == nil {
			if h, _, _ := procLoadImageW.Call(
				0,
				uintptr(unsafe.Pointer(p)),
				imageIcon,
				16, 16,
				lrLoadFromFile|lrDefaultSize,
			); h != 0 {
				return h
			}
		}
	}
	h, _, _ := procLoadIconW.Call(0, idiApplication)
	return h
}

// trayWndProc 托盘窗口的消息处理。
func trayWndProc(h uintptr, m uint32, wparam, lparam uintptr) uintptr {
	switch m {
	case wmApp + 1:
		switch uint32(lparam) {
		case wmRButtonUp, wmContextMenu:
			showTrayMenu(h)
		case wmLButtonDblClk:
			callOnShow()
		}
		return 0

	case wmDestroy:
		procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&notifyIconData{
			Size:   uint32(unsafe.Sizeof(notifyIconData{})),
			Window: h,
			ID:     1,
		})))
		procPostQuitMessage.Call(0)
		return 0
	}

	if taskbarCreated != 0 && m == taskbarCreated {
		// Explorer 重启了：图标被清掉了，重新挂一次。
		if addIcon(h) {
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(h, uintptr(m), wparam, lparam)
	return ret
}

// showTrayMenu 弹出托盘右键菜单。
func showTrayMenu(h uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	appendMenu(menu, cmdShow, "显示主窗口")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendMenu(menu, cmdHistory, "部署历史")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendMenu(menu, cmdQuit, "退出")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	// 弹菜单前必须让自己成为前台窗口，否则菜单点完不消失。
	procSetForegroundWin.Call(h)
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmReturnCmd,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		h,
		0,
	)
	// TrackPopupMenu 之后必须补一个 WM_NULL，否则菜单关不掉。
	procPostMessageW.Call(h, wmNull, 0, 0)

	switch cmd {
	case cmdShow:
		callOnShow()
	case cmdHistory:
		callOnHistory()
	case cmdQuit:
		callOnQuit()
	}
}

// appendMenu 往菜单里加一项（文本走 UTF-16）。
func appendMenu(menu uintptr, id uintptr, text string) {
	p, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	procAppendMenuW.Call(menu, mfString, id, uintptr(unsafe.Pointer(p)))
}

func callOnShow() {
	stateMu.Lock()
	fn := opts.OnShow
	stateMu.Unlock()
	if fn != nil {
		fn()
	}
}

func callOnHistory() {
	stateMu.Lock()
	fn := opts.OnHistory
	stateMu.Unlock()
	if fn != nil {
		fn()
	}
}

func callOnQuit() {
	stateMu.Lock()
	fn := opts.OnQuit
	stateMu.Unlock()
	if fn != nil {
		fn()
	}
}

// fillUTF16 把字符串塞进定长 UTF-16 数组（留一个字节给结尾的 NUL）。
func fillUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	enc := utf16.Encode([]rune(strings.TrimRight(s, "\x00")))
	if len(enc) > len(dst)-1 {
		enc = enc[:len(dst)-1]
	}
	for i := range dst {
		dst[i] = 0
	}
	copy(dst, enc)
}
