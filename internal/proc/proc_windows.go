//go:build windows

// Package proc 统一处理本地子进程的窗口行为。
package proc

import (
	"os/exec"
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
