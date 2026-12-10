//go:build windows

// Package proc 统一处理本地子进程的窗口行为。
package proc

import (
	"os/exec"
	"strconv"
	"syscall"
)

// createNoWindow 是 Win32 的 CREATE_NO_WINDOW 创建标志（0x08000000）。
//
// 本应用的 exe 是 GUI 子系统进程，**自身没有控制台**。子进程默认会因此
// 另开一个可见的控制台窗口（就是那个突然弹出来的 cmd 黑框）。
// CREATE_NO_WINDOW 明确要求不要为子进程分配控制台。
const createNoWindow = 0x08000000

// Hide 让 cmd 在后台静默运行，不弹出控制台窗口。
//
// 只影响窗口，不影响管道：stdout/stderr 仍能正常读取，
// 部署控制台面板里的 Maven 输出照常显示。
func Hide(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

// KillTree 杀掉命令**以及它的所有子进程**。
//
// 为什么不能只 Kill 直接子进程：Maven 那条命令实际是
// `cmd.exe /c call mvn.cmd …`，真正的编译器是 cmd.exe 拉起来的 java 孙进程。
// 只杀 cmd.exe 的话，java 会活下来继续吃 CPU，而且它还占着副本目录里的
// 文件 —— Windows 上文件被占用时删不掉，临时副本就永远留在 %TEMP% 里。
//
// taskkill /T 按父子关系杀整棵树，是 Windows 上最省事也最可靠的做法。
func KillTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	// taskkill 自己弹不弹窗口无所谓 —— 它很快就退出。
	_ = kill.Run()
}

// processQueryLimitedInformation 是 PROCESS_QUERY_LIMITED_INFORMATION 访问权限。
const processQueryLimitedInformation = 0x1000

// stillActive 是 GetExitCodeProcess 对「还活着」的进程返回的退出码。
const stillActive = 259

// PidAlive 这个进程号对应的进程还在不在。
//
// 用来判断「某个临时目录是不是还有个活着的进程在用」——
// 目录名里带着创建者的进程号，进程没了就可以清掉。
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		// 打不开：进程不存在，或者权限不够。都不该当成「活着」——
		// 顶多让那个目录晚点被清掉。
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}
