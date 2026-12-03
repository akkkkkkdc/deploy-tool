package wintask

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
)

// TestBuildIconContainer ICO 容器的结构要对。
func TestBuildIconContainer(t *testing.T) {
	for _, st := range []State{StateSuccess, StateFailed} {
		data, err := buildIcon(st)
		if err != nil {
			t.Fatalf("%s: buildIcon 失败: %v", st, err)
		}
		if len(data) < 6 {
			t.Fatalf("%s: ICO 太短", st)
		}
		reserved := binary.LittleEndian.Uint16(data[0:2])
		typ := binary.LittleEndian.Uint16(data[2:4])
		count := binary.LittleEndian.Uint16(data[4:6])
		if reserved != 0 || typ != 1 {
			t.Fatalf("%s: ICO 头不对: reserved=%d type=%d", st, reserved, typ)
		}
		if int(count) != len(iconSizes) {
			t.Fatalf("%s: 尺寸数量不对: %d", st, count)
		}
		// 逐项校验目录，并确认每张图都能解出来。
		for i := 0; i < int(count); i++ {
			base := 6 + 16*i
			w := int(data[base])
			h := int(data[base+1])
			if w != iconSizes[i] || h != iconSizes[i] {
				t.Fatalf("%s: 第 %d 项尺寸不对: %dx%d", st, i, w, h)
			}
			size := binary.LittleEndian.Uint32(data[base+8 : base+12])
			off := binary.LittleEndian.Uint32(data[base+12 : base+16])
			if int(off)+int(size) > len(data) {
				t.Fatalf("%s: 第 %d 项越界", st, i)
			}
			img, err := png.Decode(bytes.NewReader(data[off : off+size]))
			if err != nil {
				t.Fatalf("%s: 第 %d 张图解不开: %v", st, i, err)
			}
			if img.Bounds().Dx() != iconSizes[i] {
				t.Fatalf("%s: 第 %d 张图像素尺寸不对: %v", st, i, img.Bounds())
			}
		}
	}
}

// TestBuildIconNoIcon 空闲状态没有图标。
func TestBuildIconNoIcon(t *testing.T) {
	if _, err := buildIcon(StateIdle); err == nil {
		t.Fatal("空闲状态不该有图标")
	}
}

// TestDrawStatusIconColors 图标底色要对：
// 成功是绿的，失败是红的，符号是白的。
func TestDrawStatusIconColors(t *testing.T) {
	cases := []struct {
		state State
		base  []byte // R, G, B
	}{
		{StateSuccess, []byte{0x2E, 0xC4, 0x6B}},
		{StateFailed, []byte{0xE1, 0x4B, 0x45}},
	}
	for _, c := range cases {
		img := drawStatusIcon(32, colorOf(c.state), symbolOf(c.state))
		// 统计颜色：底色像素多，符号像素少。
		var baseCount, whiteCount int
		for y := 0; y < 32; y++ {
			for x := 0; x < 32; x++ {
				p := img.RGBAAt(x, y)
				switch {
				case p.R > 240 && p.G > 240 && p.B > 240:
					whiteCount++
				case abs(int(p.R)-int(c.base[0])) < 12 &&
					abs(int(p.G)-int(c.base[1])) < 12 &&
					abs(int(p.B)-int(c.base[2])) < 12:					baseCount++
				}
			}
		}
		if baseCount < 300 {
			t.Fatalf("%s: 底色像素太少 (%d)", c.state, baseCount)
		}
		if whiteCount < 15 {
			t.Fatalf("%s: 符号像素太少 (%d)", c.state, whiteCount)
		}
	}
}

// TestDrawStatusIconSymbols 两种状态的符号形状要不一样
// （勾和叉画出来不一样）。
func TestDrawStatusIconSymbols(t *testing.T) {
	check := drawStatusIcon(32, colorSuccess, symbolCheck)
	cross := drawStatusIcon(32, colorFailed, symbolCross)
	if bytes.Equal(pixels(check), pixels(cross)) {
		t.Fatal("对勾和叉画出来一样")
	}
}

// pixels 把图标转成可比较的字节序列。
func pixels(img *image.RGBA) []byte {
	b := image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy())
	out := make([]byte, 0, b.Dx()*b.Dy()*3)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			p := img.RGBAAt(x, y)
			out = append(out, p.R, p.G, p.B)
		}
	}
	return out
}

func colorOf(st State) color.RGBA {
	if st == StateFailed {
		return colorFailed
	}
	return colorSuccess
}

func symbolOf(st State) symbol {
	if st == StateFailed {
		return symbolCross
	}
	return symbolCheck
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

var _ = math.Abs
