//go:build windows

package wintask

import (
	"syscall"
	"testing"
	"unsafe"
)

var (
	gdi32                  = syscall.NewLazyDLL("gdi32.dll")
	procGetIconInfo        = user32.NewProc("GetIconInfo")
	procGetDIBits          = gdi32.NewProc("GetDIBits")
	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
	procGetObject          = gdi32.NewProc("GetObjectW")
)

// gdiBitmap 对应 Win32 的 BITMAP。
type gdiBitmap struct {
	Type       uint32
	Width      int32
	Height     int32
	WidthBytes uint32
	Planes     uint16
	BitsPixel  uint16
	Bits       uintptr
	Spare      uintptr
}

// iconInfo 对应 Win32 的 ICONINFO。
//
// 第一个字段 fIcon(BOOL) 不能省 —— 少了它后面字段整体错位，
// 读到的是 AND 掩码（单色 1bpp）而不是彩色位图。
type iconInfo struct {
	FIcon       int32
	HotspotX    int32
	HotspotY    int32
	MaskBitmap  uintptr
	ColorBitmap uintptr
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// TestIconFromBytes 系统能不能真的加载我们拼出来的 ICO，
// 并且渲染出的像素是不是预期的颜色。
//
// 这一步是关键：ICO 里内嵌 PNG 是 Vista+ 才支持的，
// 光看字节结构对不上没用 —— 得让 Windows 自己加载一次。
func TestIconFromBytes(t *testing.T) {
	for _, st := range []State{StateSuccess, StateFailed} {
		data, err := buildIcon(st)
		if err != nil {
			t.Fatalf("%s: buildIcon 失败: %v", st, err)
		}
		hicon, err := iconFromBytes(data)
		if err != nil {
			t.Fatalf("%s: iconFromBytes 失败: %v", st, err)
		}
		if hicon == 0 {
			t.Fatalf("%s: LoadImage 返回 0（系统不接受这个 ICO）", st)
		}
		defer procDestroyIcon.Call(hicon)

		var ii iconInfo
		ok, _, _ := procGetIconInfo.Call(hicon, uintptr(unsafe.Pointer(&ii)))
		if ok == 0 {
			t.Fatalf("%s: GetIconInfo 失败", st)
		}
		if ii.ColorBitmap == 0 {
			t.Fatalf("%s: 没有彩色位图", st)
		}

		// 尺寸别写死：LoadImage 挑哪个尺寸取决于系统图标大小设置。
		var bm gdiBitmap
		ok, _, _ = procGetObject.Call(ii.ColorBitmap,
			uintptr(unsafe.Sizeof(bm)), uintptr(unsafe.Pointer(&bm)))
		if ok == 0 {
			t.Fatalf("%s: GetObject 拿不到位图信息", st)
		}
		w, h := int(bm.Width), int(bm.Height)
		if w <= 0 || h <= 0 {
			t.Fatalf("%s: 位图尺寸异常 %dx%d", st, w, h)
		}
		if bm.BitsPixel != 32 {
			t.Fatalf("%s: 彩色位图是 %d bpp，期望 32", st, bm.BitsPixel)
		}

		dc, _, _ := procCreateCompatibleDC.Call(0)
		if dc == 0 {
			t.Fatal("CreateCompatibleDC 失败")
		}
		defer procDeleteDC.Call(dc)
		old, _, _ := procSelectObject.Call(dc, ii.ColorBitmap)
		defer procSelectObject.Call(dc, old)

		hdr := bitmapInfoHeader{
			Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			Width:    int32(w),
			Height:   -int32(h), // 负数 = 自上而下
			Planes:   1,
			BitCount: 32,
		}
		buf := make([]byte, w*h*4)
		lines, _, _ := procGetDIBits.Call(
			dc, ii.ColorBitmap, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&hdr)), 0)
		if lines == 0 {
			t.Fatalf("%s: GetDIBits 拿不到像素", st)
		}

		// 统计像素：底色应该占多数，符号是白的。
		var baseCount, whiteCount int
		want := baseOf(st)
		for i := 0; i < w*h; i++ {
			b, g, r := buf[i*4], buf[i*4+1], buf[i*4+2]
			switch {
			case r > 235 && g > 235 && b > 235:
				whiteCount++
			case absInt(int(r)-int(want[0])) < 14 &&
				absInt(int(g)-int(want[1])) < 14 &&
				absInt(int(b)-int(want[2])) < 14:
				baseCount++
			}
		}
		// 底色是实心圆，至少占画面的 1/4（留足余量给抗锯齿边缘）。
		if baseCount < w*h/4 {
			t.Fatalf("%s: 底色像素太少 (%d/%d) —— 系统可能没按 PNG 正确解码", st, baseCount, w*h)
		}
		if whiteCount < 15 {
			t.Fatalf("%s: 符号像素太少 (%d)", st, whiteCount)
		}
	}
}

// TestIconFromBytesInvalid 坏数据不能变成一个"看起来正常"的图标。
func TestIconFromBytesInvalid(t *testing.T) {
	hicon, err := iconFromBytes([]byte("not an icon at all"))
	if err == nil && hicon != 0 {
		procDestroyIcon.Call(hicon)
		t.Fatal("坏数据不该创建出图标")
	}
	// err != nil 是合法的失败方式；err == nil 时必须保证 hicon == 0。
}

func baseOf(st State) [3]byte {
	if st == StateFailed {
		return [3]byte{0xE1, 0x4B, 0x45}
	}
	return [3]byte{0x2E, 0xC4, 0x6B}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
