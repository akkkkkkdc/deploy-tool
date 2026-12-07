//go:build windows

package gitx

import (
	"os/exec"
	"syscall"
)

// hideWindow 让 git 子进程**不弹控制台窗口**。
//
// DeployTool.exe 是 windowsgui 程序（自己没有控制台）。Windows 会给
// console 类型的子进程（git.exe 就是）分配一个新控制台 —— 用户屏幕上
// 就会「唰」地闪一个黑框，部署一次闪一次。
//
// CREATE_NO_WINDOW + HideWindow 把这个窗口藏掉。
// （CREATE_NO_WINDOW 的值是 0x08000000，Go 的 syscall 包里没有常量。）
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
