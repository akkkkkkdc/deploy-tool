//go:build windows

package main

import (
	"strings"
	"syscall"
	"unsafe"
)

// 单实例：同一台机器上只允许跑一份。
//
// 场景：双击 exe 时手抖点出两下，或者习惯性再点一次 —— 结果开了两个窗口，
// 两份程序各开各的数据库连接、各跑各的部署，看着像"界面卡住了"其实是两份在抢。
//
// 做法：用一个**命名互斥量**当"占位牌"。第一个进程拿到它；
// 后面的进程发现牌子已经被占，就把已有的那个窗口叫到前台，自己直接退出。
// 进程退出时系统自动释放互斥量，所以被 kill 掉也不会留下死锁。
//
// 互斥量名字带 `Local\` 前缀 = 只在当前登录会话内互斥
// （不同用户同时登录跑各自的实例是合理的，不该互相拦）。
const singleInstanceMutexName = `Local\DeployToolSingleInstance`

// windowClassPrefix 是 main.go 里 windowClassName 的前缀。
//
// 类名带 PID，所以没法按完整类名去找"别人的窗口"，
// 只能按前缀扫一遍顶层窗口。
const windowClassPrefix = "DeployToolWindow_"

// swRestore 恢复窗口（最小化的窗口要先恢复再置前）。
const swRestore = 9

var (
	kernel32SI             = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW       = kernel32SI.NewProc("CreateMutexW")
	procCloseHandle        = kernel32SI.NewProc("CloseHandle")
	procGetCurrentThreadID = kernel32SI.NewProc("GetCurrentThreadId")

	procEnumWindows        = user32.NewProc("EnumWindows")
	procGetClassNameW      = user32.NewProc("GetClassNameW")
	procGetForegroundWin   = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadPID = user32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput  = user32.NewProc("AttachThreadInput")
)

// singleInstanceMutex 持有互斥量句柄直到进程结束。
//
// 故意不 CloseHandle：进程退出时系统会自己释放，
// 中途关掉反而会让第二个实例误判成"没有人在跑"。
var singleInstanceMutex uintptr

// ensureSingleInstance 返回 true 表示"你是唯一的一份，继续启动"。
//
// 返回 false 时已经把已有的窗口叫到前台了，调用方直接 return 即可。
func ensureSingleInstance() bool {
	h, alreadyExists := acquireInstanceMutex(singleInstanceMutexName)
	if h == 0 && !alreadyExists {
		// 拿不到互斥量（权限、句柄耗尽等）—— 放行，别因为这个让软件打不开。
		return true
	}
	if alreadyExists {
		focusExistingInstance()
		return false
	}
	singleInstanceMutex = h
	return true
}

// acquireInstanceMutex 尝试占住一个命名互斥量。
//
// 返回 (句柄, 这个名字是不是已经被别人占了)。
// 句柄为 0 且没被占 = 系统没给，互斥量机制本身失败。
func acquireInstanceMutex(name string) (handle uintptr, alreadyExists bool) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		// 名字都转不成 UTF-16，基本不可能。
		return 0, false
	}

	h, _, lastErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(p)))
	if h == 0 {
		return 0, false
	}
	if lastErr == syscall.ERROR_ALREADY_EXISTS {
		// 同名互斥量已经存在：牌子被别人占了。自己这份句柄用不上，关掉。
		procCloseHandle.Call(h)
		return 0, true
	}
	return h, false
}

// isOurWindowClass 判断一个窗口类名是不是本程序的。
func isOurWindowClass(name string) bool {
	return strings.HasPrefix(name, windowClassPrefix)
}

// findExistingWindow 扫一遍顶层窗口，找本程序那个主窗口。
//
// 可见的优先；但窗口被收进托盘时它是隐藏的，也得找得到 ——
// 否则用户双击 exe（程序在托盘里）会什么反应都没有。
func findExistingWindow() uintptr {
	var foundVisible, foundHidden uintptr

	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if foundVisible != 0 {
			return 0 // 找到了可见的，停
		}
		var buf [64]uint16
		n, _, _ := procGetClassNameW.Call(
			hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			return 1
		}
		if !isOurWindowClass(syscall.UTF16ToString(buf[:int(n)])) {
			return 1
		}
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
			if foundHidden == 0 {
				foundHidden = hwnd
			}
			return 1
		}
		foundVisible = hwnd
		return 0
	})
	procEnumWindows.Call(cb, 0)
	if foundVisible != 0 {
		return foundVisible
	}
	return foundHidden
}

// focusExistingInstance 把已经在跑的那个窗口叫到前台。
func focusExistingInstance() {
	hwnd := findExistingWindow()
	if hwnd == 0 {
		// 有互斥量但找不到窗口：对方可能还在启动中（WebView2 要几百毫秒）。
		// 什么都不做直接退出就行 —— 用户再点一次就好。
		return
	}

	// 收进托盘时窗口是隐藏的，SW_RESTORE 不一定把它显示出来，
	// 先显式 SHOW 一次，再恢复（最小化的窗口要先恢复，不然置前了也看不见）。
	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
		procShowWindow.Call(hwnd, swShow)
	}
	procShowWindow.Call(hwnd, swRestore)

	// SetForegroundWindow 有"前台锁"：刚启动的进程通常没资格抢前台。
	// 标准绕法是把自己挂到当前前台窗口的输入线程上，抢完再摘掉。
	fg, _, _ := procGetForegroundWin.Call()
	myTid, _, _ := procGetCurrentThreadID.Call()
	var fgTid uintptr
	if fg != 0 {
		fgTid, _, _ = procGetWindowThreadPID.Call(fg, 0)
	}

	if fgTid != 0 && fgTid != myTid {
		procAttachThreadInput.Call(myTid, fgTid, 1)
		procSetForegroundWnd.Call(hwnd)
		procSetFocus.Call(hwnd)
		procAttachThreadInput.Call(myTid, fgTid, 0)
		return
	}
	procSetForegroundWnd.Call(hwnd)
	procSetFocus.Call(hwnd)
}
