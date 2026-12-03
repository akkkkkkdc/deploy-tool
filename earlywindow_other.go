//go:build !windows

package main

// 非 Windows 平台无需提前显示窗口。
func showWindowEarly(className string, bgR, bgG, bgB uint8) {}
