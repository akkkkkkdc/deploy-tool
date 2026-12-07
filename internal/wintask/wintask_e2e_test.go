//go:build windows

package wintask

import (
	"os"
	"testing"
)

// TestE2EOnRunningApp 在**真实运行的程序窗口**上验一遍整条链路。
//
// 普通 `go test ./...` 会跳过（没有环境变量）。
// 真机验证时由 dtshot 在私有桌面上启动真程序，再用 driver 脚本调用
// 编译好的测试二进制，并设置 DEPLOYTOOL_WINTASK_PID。
//
// 现在这条链路只做一件事：闪烁。所以这里只断言**窗口图标从头到尾没被动过** ——
// Wails 设的小图标必须还是原来那个句柄，大图标也必须保持原样。
func TestE2EOnRunningApp(t *testing.T) {
	pid := os.Getenv("DEPLOYTOOL_WINTASK_PID")
	if pid == "" {
		t.Skip("需要 DEPLOYTOOL_WINTASK_PID（真机验证时由 driver 脚本设置）")
	}
	className := "DeployToolWindow_" + pid

	hwnd, err := findWindow(className)
	if err != nil {
		t.Fatalf("按类名找不到真实窗口: %v", err)
	}
	t.Logf("找到真实窗口 class=%s hwnd=%x", className, hwnd)

	origBig, origSmall := iconNow(hwnd)
	t.Logf("原始图标 big=%x small=%x", origBig, origSmall)
	if origSmall == 0 {
		t.Fatal("原始小图标是 0 —— Wails 没设小图标？测试前提不成立")
	}

	check := func(step string) {
		t.Helper()
		big, small := iconNow(hwnd)
		if big != origBig || small != origSmall {
			t.Fatalf("%s 动了窗口图标（big=%x small=%x，期望 big=%x small=%x）",
				step, big, small, origBig, origSmall)
		}
	}

	// 部署开始：Reset。
	Reset(className)
	check("Reset")

	// 部署成功 / 失败：都只闪，不动图标。
	for _, st := range []State{StateSuccess, StateFailed} {
		if err := Notify(className, st); err != nil {
			t.Fatalf("%s: Notify 失败: %v", st, err)
		}
		check("Notify(" + st.String() + ")")
	}

	// 用户点开窗口：停闪，也不动图标。
	if err := Ack(className); err != nil {
		t.Fatalf("Ack 失败: %v", err)
	}
	check("Ack")

	t.Logf("全程图标未被动过 big=%x small=%x", origBig, origSmall)
}
