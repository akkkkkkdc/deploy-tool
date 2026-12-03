//go:build !windows

// Package proc 统一处理本地子进程的窗口行为。
package proc

import "os/exec"

// Hide 在非 Windows 平台上无需处理（没有控制台窗口的概念）。
func Hide(cmd *exec.Cmd) {}
