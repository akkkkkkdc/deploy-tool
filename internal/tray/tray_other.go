//go:build !windows

package tray

// Start 非 Windows 平台没有托盘实现。
//
// 这个工具只出 Windows 版（WebView2），所以这里只是让包在别的平台也能编译。
func Start(o Options) bool {
	return false
}

// Stop 非 Windows 平台没有托盘实现。
func Stop() {}

// Notify 非 Windows 平台没有托盘实现。
func Notify(title, text string) {}

// SetTooltip 非 Windows 平台没有托盘实现。
func SetTooltip(text string) {}
