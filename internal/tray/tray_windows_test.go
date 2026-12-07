//go:build windows

package tray

import (
	"testing"
	"unsafe"
)

// NOTIFYICONDATAW 的字段偏移必须和 C 结构体完全一致，
// 否则 Shell_NotifyIconW 会直接失败（而且失败得很隐蔽：图标根本不出现）。
//
// x64 下的 C 布局（MSVC 自然对齐，shellapi.h）：
//
//	0    cbSize
//	8    hWnd
//	16   uID
//	20   uFlags
//	24   uCallbackMessage
//	32   hIcon
//	40   szTip[128]
//	296  dwState
//	300  dwStateMask
//	304  szInfo[256]
//	816  uVersion
//	820  szInfoTitle[64]
//	948  dwInfoFlags
//	952  guidItem
//	968  hBalloonIcon
//	976  sizeof
func TestNotifyIconDataLayout(t *testing.T) {
	var n notifyIconData
	if got := unsafe.Sizeof(n); got != 976 {
		t.Fatalf("NOTIFYICONDATAW 大小不对：%d，期望 976", got)
	}
	cases := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"cbSize", offset(n, "Size"), 0},
		{"hWnd", offset(n, "Window"), 8},
		{"uID", offset(n, "ID"), 16},
		{"uFlags", offset(n, "Flags"), 20},
		{"uCallbackMessage", offset(n, "CallbackMessage"), 24},
		{"hIcon", offset(n, "Icon"), 32},
		{"szTip", offset(n, "Tip"), 40},
		{"dwState", offset(n, "State"), 296},
		{"dwStateMask", offset(n, "StateMask"), 300},
		{"szInfo", offset(n, "Info"), 304},
		{"uVersion", offset(n, "Version"), 816},
		{"szInfoTitle", offset(n, "InfoTitle"), 820},
		{"dwInfoFlags", offset(n, "InfoFlags"), 948},
		{"guidItem", offset(n, "GUID"), 952},
		{"hBalloonIcon", offset(n, "BalloonIcon"), 968},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s 偏移不对：%d，期望 %d", c.name, c.got, c.want)
		}
	}
}

// offset 取结构体字段的字节偏移。
func offset(n notifyIconData, field string) uintptr {
	switch field {
	case "Size":
		return unsafe.Offsetof(n.Size)
	case "Window":
		return unsafe.Offsetof(n.Window)
	case "ID":
		return unsafe.Offsetof(n.ID)
	case "Flags":
		return unsafe.Offsetof(n.Flags)
	case "CallbackMessage":
		return unsafe.Offsetof(n.CallbackMessage)
	case "Icon":
		return unsafe.Offsetof(n.Icon)
	case "Tip":
		return unsafe.Offsetof(n.Tip)
	case "State":
		return unsafe.Offsetof(n.State)
	case "StateMask":
		return unsafe.Offsetof(n.StateMask)
	case "Info":
		return unsafe.Offsetof(n.Info)
	case "Version":
		return unsafe.Offsetof(n.Version)
	case "InfoTitle":
		return unsafe.Offsetof(n.InfoTitle)
	case "InfoFlags":
		return unsafe.Offsetof(n.InfoFlags)
	case "GUID":
		return unsafe.Offsetof(n.GUID)
	case "BalloonIcon":
		return unsafe.Offsetof(n.BalloonIcon)
	}
	return 0
}

// MSG 的布局同样要对：GetMessageW 直接往这块内存里写。
func TestMsgLayout(t *testing.T) {
	var m msg
	if got := unsafe.Sizeof(m); got != 48 {
		t.Fatalf("MSG 大小不对：%d，期望 48", got)
	}
	if got := unsafe.Offsetof(m.Window); got != 0 {
		t.Errorf("MSG.hwnd 偏移不对：%d，期望 0", got)
	}
	if got := unsafe.Offsetof(m.Message); got != 8 {
		t.Errorf("MSG.message 偏移不对：%d，期望 8", got)
	}
	if got := unsafe.Offsetof(m.WParam); got != 16 {
		t.Errorf("MSG.wParam 偏移不对：%d，期望 16", got)
	}
	if got := unsafe.Offsetof(m.LParam); got != 24 {
		t.Errorf("MSG.lParam 偏移不对：%d，期望 24", got)
	}
	if got := unsafe.Offsetof(m.PtX); got != 36 {
		t.Errorf("MSG.pt 偏移不对：%d，期望 36", got)
	}
}

// WNDCLASSEXW 布局。
func TestWndClassExLayout(t *testing.T) {
	var w wndClassEx
	if got := unsafe.Sizeof(w); got != 80 {
		t.Fatalf("WNDCLASSEXW 大小不对：%d，期望 80", got)
	}
	if got := unsafe.Offsetof(w.WndProc); got != 8 {
		t.Errorf("WNDCLASSEXW.lpfnWndProc 偏移不对：%d，期望 8", got)
	}
	if got := unsafe.Offsetof(w.Instance); got != 24 {
		t.Errorf("WNDCLASSEXW.hInstance 偏移不对：%d，期望 24", got)
	}
	if got := unsafe.Offsetof(w.ClassName); got != 64 {
		t.Errorf("WNDCLASSEXW.lpszClassName 偏移不对：%d，期望 64", got)
	}
}

// fillUTF16 截断与补零。
func TestFillUTF16(t *testing.T) {
	buf := make([]uint16, 8)
	fillUTF16(buf, "abc")
	if buf[0] != 'a' || buf[1] != 'b' || buf[2] != 'c' || buf[3] != 0 {
		t.Fatalf("内容不对：%v", buf[:4])
	}
	// 超长必须截断，并保证最后一个是 NUL。
	long := make([]uint16, 8)
	fillUTF16(long, "0123456789")
	if long[7] != 0 {
		t.Fatalf("截断后没有留 NUL：%v", long)
	}
	if long[0] != '0' || long[6] != '6' {
		t.Fatalf("截断结果不对：%v", long)
	}
}
