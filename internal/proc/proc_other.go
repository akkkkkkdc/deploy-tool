//go:build !windows

// Package proc 统一处理本地子进程的窗口行为。
package proc

import (
	"os/exec"
	"syscall"
)

// Hide 在非 Windows 平台上无需处理（没有控制台窗口的概念）。
func Hide(cmd *exec.Cmd) {}

// KillTree 在非 Windows 平台上只杀直接子进程。
//
// Windows 那边用 taskkill /T 按父子关系杀整棵树（cmd.exe → java → …）。
func KillTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

// PidAlive 这个进程号对应的进程还在不在。
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	// EPERM 说明进程在，只是我们没权限看它。
	return err == nil || err == syscall.EPERM
}
