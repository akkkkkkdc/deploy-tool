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
// 证明的是三件在单元测试里证明不了的事：
//  1. Wails 窗口的类名确实是 DeployToolWindow_<pid>，
//     FindWindowW 能找到它（app.go 用的就是这条路）；
//  2. 换上去的图标，Windows 读回来像素确实是绿的 / 红的；
//  3. Reset 之后窗口回到原状：
//     大图标回到 0（Wails 只单独设了小图标，大图标走窗口类），
//     小图标回到 Wails 自己那个（不能被清掉）。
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

	// 原始状态：Wails 设了小图标，大图标没有单独设。
	origBig, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0)
	origSmall, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0)
	t.Logf("原始图标 big=%x small=%x", origBig, origSmall)
	if origSmall == 0 {
		t.Fatal("原始小图标是 0 —— Wails 没设小图标？测试前提不成立")
	}

	for _, tc := range []struct {
		st        State
		wantGreen bool
	}{
		{StateSuccess, true},
		{StateFailed, false},
	} {
		if err := Notify(className, tc.st); err != nil {
			t.Fatalf("%s: Notify 失败: %v", tc.st, err)
		}
		big, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0)
		if big == 0 {
			t.Fatalf("%s: 真实窗口的大图标没换上去", tc.st)
		}
		small, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0)
		if small == 0 {
			t.Fatalf("%s: 真实窗口的小图标没换上去", tc.st)
		}

		green, red, white := countIconPixels(t, big)
		t.Logf("%s: 绿=%d 红=%d 白=%d", tc.st, green, red, white)
		if tc.wantGreen {
			if green < 100 {
				t.Fatalf("%s: 绿色像素只有 %d 个", tc.st, green)
			}
			if red > 0 {
				t.Fatalf("%s: 混进了 %d 个红色像素", tc.st, red)
			}
		} else {
			if red < 100 {
				t.Fatalf("%s: 红色像素只有 %d 个", tc.st, red)
			}
			if green > 0 {
				t.Fatalf("%s: 混进了 %d 个绿色像素", tc.st, green)
			}
		}
		if white < 15 {
			t.Fatalf("%s: 白色符号像素只有 %d 个", tc.st, white)
		}
	}

	// Reset 之后必须回到原状。
	Reset(className)
	big, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconBig, 0)
	small, _, _ := procSendMessageW.Call(hwnd, wmGetIcon, iconSmall, 0)
	t.Logf("Reset 后 big=%x small=%x", big, small)
	if big != origBig {
		t.Fatalf("Reset 后大图标是 %x，期望 %x", big, origBig)
	}
	if small != origSmall {
		t.Fatalf("Reset 后小图标是 %x，期望 %x（不能被清掉）", small, origSmall)
	}
}
