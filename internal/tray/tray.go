// Package tray 提供 Windows 系统托盘图标。
//
// Wails v2 自带的托盘（pkg/buildassets/onhold/tray）到 v2.10.2 仍然是
// "onhold" 状态 —— pkg/runtime 里没有任何 Tray API，pkg/options 里也没有
// 对应字段，所以这里自己用 Win32 实现：
//
//   - 一个 message-only 窗口（HWND_MESSAGE）+ 自己的消息循环（跑在独立线程上）
//   - Shell_NotifyIconW 挂托盘图标
//   - 右键弹菜单：显示主窗口 / 部署历史 / 退出
//   - 左键双击：显示主窗口
//
// 之所以用 message-only 窗口而不是普通窗口：它不出现在任务栏、不抢焦点，
// 也不会和 Wails 自己的主窗口抢消息循环。
package tray

import "sync/atomic"

// Options 托盘的行为。
type Options struct {
	// Tooltip 鼠标悬停在托盘图标上时显示的文字。
	Tooltip string
	// OnShow 左键双击托盘图标、或菜单点「显示主窗口」时调用。
	OnShow func()
	// OnHistory 菜单点「部署历史」时调用。
	OnHistory func()
	// OnQuit 菜单点「退出」时调用。
	OnQuit func()
}

// ready 托盘图标是否已经挂上。
//
// 调用方（main.go）靠它决定要不要开 HideWindowOnClose ——
// 万一托盘没起来还把窗口隐藏了，用户就再也找不到这个程序了。
var ready atomic.Bool

// Ready 托盘图标是否可用。
func Ready() bool {
	return ready.Load()
}
