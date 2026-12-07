//go:build !windows

package gitx

import "os/exec"

// hideWindow 非 Windows 上不需要处理 —— 没有控制台窗口的问题。
func hideWindow(cmd *exec.Cmd) {}
