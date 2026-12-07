//go:build windows

package wintask

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procFindWindowW      = user32.NewProc("FindWindowW")
	procFlashWindowEx    = user32.NewProc("FlashWindowEx")
	procGetForegroundWin = user32.NewProc("GetForegroundWindow")
	procIsWindow         = user32.NewProc("IsWindow")
)

const (
	// flashwStop 停止闪烁，系统把窗口恢复到原始状态。
	flashwStop = 0x00000000
	// flashwTray 只闪任务栏按钮。
	flashwTray = 0x00000002
	// flashwTimer 一直闪，直到用 FLASHW_STOP 停掉。
	flashwTimer = 0x00000004
	// flashwTimerNoFg 一直闪，直到窗口进入前台。
	//
	// 这正是我们要的："有未读结果"，用户点开窗口就自动停。
	flashwTimerNoFg = 0x0000000C
)

// procGetWindowThreadProcessId 单独声明，不并进上面那个 var 块 ——
// 那块的对齐是既有的（这几个文件本来就不是 gofmt-clean），不去动它。
var procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")

// sameProcess 两个窗口句柄是不是属于同一个进程。
//
// 监视器原来只比 HWND（fg == hwnd）。这在"一个进程只有一个顶层窗口"时够用，
// 但一旦进程里有别的窗口抢到前台（WebView2 的宿主窗口、弹出的对话框、
// 托盘/菜单的宿主窗口等），点开任务栏按钮后 fg 就不是 hwnd，
// 监视器会一直等到下次部署开始才被 Reset 收掉。
// 改成"前台窗口是不是我们这个进程的"更稳：用户点开的只要是本应用，
// 就该把上次的结果撤掉。
func sameProcess(a, b uintptr) bool {
	if a == 0 || b == 0 {
		return false
	}
	var pa, pb uint32
	procGetWindowThreadProcessId.Call(a, uintptr(unsafe.Pointer(&pa)))
	procGetWindowThreadProcessId.Call(b, uintptr(unsafe.Pointer(&pb)))
	return pa != 0 && pa == pb
}

// ownedBySelf 这个窗口是不是我们自己的进程建的。
//
// 类名已经带 PID（main.go 的 windowClassName），正常情况下不可能匹配到别的进程；
// 这里再核一次 PID，是因为 Ack 由前端事件触发、调用时机不可控，
// 宁可什么都不做，也不能去动别的进程的窗口。
func ownedBySelf(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid != 0 && int(pid) == os.Getpid()
}

// ── 调试日志 ────────────────────────────────────────────────────────────────
//
// "用户点开窗口后闪烁停没停"在自动化环境里读不出来（私有桌面连 Explorer 都没有），
// 所以把闪烁链路上的每一步写成日志，下次实机测试就能直接看到走到了哪一步。
//
// 日志在 %TEMP%\deploytool-wintask.log，超过 256KB 自动清空。
// 不想留就设 DEPLOYTOOL_WINTASK_LOG=off。

var (
	dbgOnce sync.Once
	dbgFile *os.File
	dbgOff  bool
)

func dbgLog(format string, a ...any) {
	dbgOnce.Do(func() {
		if os.Getenv("DEPLOYTOOL_WINTASK_LOG") == "off" {
			dbgOff = true
			return
		}
		p := os.Getenv("DEPLOYTOOL_WINTASK_LOG")
		if p == "" {
			p = filepath.Join(os.TempDir(), "deploytool-wintask.log")
		}
		if st, err := os.Stat(p); err == nil && st.Size() > 256*1024 {
			os.Truncate(p, 0)
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			dbgOff = true
			return
		}
		dbgFile = f
	})
	if dbgOff || dbgFile == nil {
		return
	}
	fmt.Fprintf(dbgFile, "%s [pid %d] %s\n",
		time.Now().Format("15:04:05.000"), os.Getpid(), fmt.Sprintf(format, a...))
}

// flashWindowInfo 对应 Win32 的 FLASHWINFO。
//
// 注意窗口句柄在结构体里面 —— FlashWindowEx 只收这一个参数：
//
//	BOOL FlashWindowEx([in] PFLASHWINFO pfwi);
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

// 闪烁监视器 bookkeeping：每个窗口最多一个在跑。
var (
	watchMu  sync.Mutex
	watchers = map[uintptr]chan struct{}{}
)

// Notify 部署有结果了：让任务栏按钮开始闪。
//
// **只闪，不动窗口图标。**
//
// 以前会把窗口图标换成绿勾 / 红叉，等用户点开窗口再换回去 ——
// 实机上"换回去"这一步一直不可靠，图标会永久挂在任务栏和标题栏上。
// 现在彻底不碰图标：任务栏闪烁本身就是"有未读结果"的信号，
// 用户点开窗口（前台监视器或前端 focus 事件）就停。
//
// st == StateIdle（部署被取消等）不闪，直接把上一次的闪烁收掉。
func Notify(className string, st State) error {
	if st == StateIdle {
		Reset(className)
		return nil
	}
	hwnd, err := findWindow(className)
	if err != nil {
		dbgLog("Notify(%s) 找不到窗口: %v", st, err)
		return err
	}
	startFlash(hwnd)
	watchForeground(hwnd)
	dbgLog("Notify(%s) hwnd=%x 开始闪烁并监视前台（不动图标）", st, hwnd)
	return nil
}

// Ack 用户已经看到窗口了：停闪。
//
// 触发源是前端 —— 窗口 focus / 重新可见 / 任意键鼠操作。
// 后台轮询 GetForegroundWindow 只是兜底；前端事件是"用户确实在看这个窗口"
// 的直接证据，而且天然只属于本进程的窗口。
//
// 幂等：没在闪的时候调用什么都不做。
func Ack(className string) error {
	hwnd, err := findWindow(className)
	if err != nil {
		dbgLog("Ack 找不到窗口: %v", err)
		return err
	}
	if !ownedBySelf(hwnd) {
		dbgLog("Ack 窗口 hwnd=%x 不属于本进程，放弃", hwnd)
		return errors.New("窗口不属于本进程")
	}
	dbgLog("Ack hwnd=%x（前端触发）停闪", hwnd)
	stopWatch(hwnd)
	stopFlash(hwnd)
	return nil
}

// Reset 停止闪烁。
//
// 部署开始时调用：把上次的结果清掉。
func Reset(className string) {
	hwnd, err := findWindow(className)
	if err != nil {
		return
	}
	dbgLog("Reset hwnd=%x（部署开始）停闪", hwnd)
	stopWatch(hwnd)
	stopFlash(hwnd)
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
		Size:  uint32(unsafe.Sizeof(flashWindowInfo{})),
		Hwnd:  hwnd,
		Flags: flashwStop,
	}
	procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
}

// watchForeground 盯着窗口什么时候被点到前台，一到就停闪。
//
// FLASHW_TIMERNOFG 理论上系统自己就会停，但不同 Windows 版本表现不完全一致，
// 而且窗口在前台时这个标志可能压根没真的闪起来。
// 这里自己轮询确认一次，保证"点开窗口 → 不再闪"这条一定成立。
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
		// 只在状态变化时写日志，不能每个 tick 都写（4 行/秒会撑爆日志）。
		lastFg := uintptr(0)
		for {
			select {
			case <-ch:
				return
			case <-ticker.C:
				alive, _, _ := procIsWindow.Call(hwnd)
				if alive == 0 {
					// 窗口没了，监视结束。
					dbgLog("watchForeground hwnd=%x 窗口已销毁，监视结束", hwnd)
					dropWatcher(hwnd, ch)
					return
				}
				fg, _, _ := procGetForegroundWin.Call()
				if fg != lastFg {
					dbgLog("watchForeground hwnd=%x 前台窗口变成 %x（本窗口=%v）",
						hwnd, fg, fg == hwnd || sameProcess(fg, hwnd))
					lastFg = fg
				}
				if fg != 0 && (fg == hwnd || sameProcess(fg, hwnd)) {
					dbgLog("watchForeground hwnd=%x 已到前台，停闪", hwnd)
					stopFlash(hwnd)
					dropWatcher(hwnd, ch)
					return
				}
			}
		}
	}()
}

// dropWatcher 只删掉自己这一轮的监视记录（别的轮次可能已经接管了）。
func dropWatcher(hwnd uintptr, ch chan struct{}) {
	watchMu.Lock()
	if watchers[hwnd] == ch {
		delete(watchers, hwnd)
	}
	watchMu.Unlock()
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

// watching 这个窗口现在有没有监视器在跑（给测试用）。
func watching(hwnd uintptr) bool {
	watchMu.Lock()
	defer watchMu.Unlock()
	_, ok := watchers[hwnd]
	return ok
}
