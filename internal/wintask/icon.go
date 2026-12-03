package wintask

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// 状态图标的配色。
//
// 底色用饱和的绿/红，符号用纯白 —— 任务栏通常在浅色或深色背景上，
// 实心高饱和的圆在任何背景上都能认出来。
var (
	colorSuccess = color.RGBA{R: 0x2E, G: 0xC4, B: 0x6B, A: 0xFF}
	colorFailed  = color.RGBA{R: 0xE1, G: 0x4B, B: 0x45, A: 0xFF}
	colorSymbol  = color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
)

// iconSizes 图标里放的尺寸。
//
// 任务栏用 16/24/32（Windows 会按缩放挑），标题栏用 16/32，
// Alt-Tab 用 32。多给几个尺寸，缩放才不会糊。
var iconSizes = []int{16, 24, 32, 48}

// buildIcon 构造一个 .ico 字节流。
//
// 格式（ICO container）：
//
//	ICONDIR      reserved(u16) type(u16)=1 count(u16)
//	ICONDIRENTRY × count   每项 16 字节
//	各张图片的数据
//
// Vista 起 ICO 允许直接内嵌 PNG，所以每张图就用 PNG 编码 ——
// 比手工拼 BMP 简单得多，而且 16px 的图标 PNG 压缩后更小。
func buildIcon(st State) ([]byte, error) {
	if st != StateSuccess && st != StateFailed {
		return nil, errNoIcon
	}
	base := colorSuccess
	symbol := symbolCheck
	if st == StateFailed {
		base = colorFailed
		symbol = symbolCross
	}

	type entry struct {
		size int
		data []byte
	}
	entries := make([]entry, 0, len(iconSizes))
	for _, s := range iconSizes {
		img := drawStatusIcon(s, base, symbol)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, err
		}
		entries = append(entries, entry{size: s, data: buf.Bytes()})
	}

	var out bytes.Buffer
	// ICONDIR
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // type = icon
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(entries)))

	offset := 6 + 16*len(entries)
	for _, e := range entries {
		w := e.size
		if w > 255 {
			w = 0 // 256 在这个字段里用 0 表示
		}
		out.WriteByte(byte(w))
		out.WriteByte(byte(w))
		out.WriteByte(0) // 调色板颜色数（truecolor 写 0）
		out.WriteByte(0) // reserved
		_ = binary.Write(&out, binary.LittleEndian, uint16(1))  // planes
		_ = binary.Write(&out, binary.LittleEndian, uint16(32)) // bit count
		_ = binary.Write(&out, binary.LittleEndian, uint32(len(e.data)))
		_ = binary.Write(&out, binary.LittleEndian, uint32(offset))
		offset += len(e.data)
	}
	for _, e := range entries {
		out.Write(e.data)
	}
	return out.Bytes(), nil
}

// symbol 图标里的符号。
type symbol int

const (
	symbolCheck symbol = iota
	symbolCross
)

// drawStatusIcon 画一个 size×size 的状态图标：实心圆底 + 白色符号。
func drawStatusIcon(size int, base color.RGBA, sym symbol) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	c := float64(size-1) / 2
	r := c - 0.5

	// 圆底（边缘 1px 软过渡，不做抗锯齿也没关系，任务栏尺寸下看不出来）
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)-c, float64(y)-c
			d := math.Sqrt(dx*dx + dy*dy)
			a := clamp(r + 0.5 - d, 0, 1)
			if a <= 0 {
				continue
			}
			img.SetRGBA(x, y, blend(base, color.RGBA{0, 0, 0, 0}, a))
		}
	}

	// 符号
	unit := func(x, y float64) (float64, float64) {
		return c + x*c, c + y*c
	}
	w := math.Max(1, float64(size)/8)
	switch sym {
	case symbolCross:
		// 叉：两条对角线
		x0, y0 := unit(-0.32, -0.32)
		x1, y1 := unit(0.32, 0.32)
		drawLine(img, x0, y0, x1, y1, colorSymbol, w)
		x2, y2 := unit(0.32, -0.32)
		x3, y3 := unit(-0.32, 0.32)
		drawLine(img, x2, y2, x3, y3, colorSymbol, w)
	default:
		// 对勾：短边 + 长边
		x0, y0 := unit(-0.42, 0.02)
		x1, y1 := unit(-0.10, 0.34)
		drawLine(img, x0, y0, x1, y1, colorSymbol, w)
		x2, y2 := unit(-0.10, 0.34)
		x3, y3 := unit(0.45, -0.38)
		drawLine(img, x2, y2, x3, y3, colorSymbol, w)
	}
	return img
}

// drawLine 画一条带圆头的粗线段。
func drawLine(img *image.RGBA, x0, y0, x1, y1 float64, col color.RGBA, width float64) {
	steps := int(math.Max(math.Abs(x1-x0), math.Abs(y1-y0))*2) + 1
	rad := width / 2
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		px := x0 + (x1-x0)*t
		py := y0 + (y1-y0)*t
		for dy := -int(math.Ceil(rad)); dy <= int(math.Ceil(rad)); dy++ {
			for dx := -int(math.Ceil(rad)); dx <= int(math.Ceil(rad)); dx++ {
				x := int(math.Round(px)) + dx
				y := int(math.Round(py)) + dy
				if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
					continue
				}
				d := math.Hypot(float64(dx), float64(dy))
				a := clamp(rad+0.5-d, 0, 1)
				if a <= 0 {
					continue
				}
				old := img.RGBAAt(x, y)
				img.SetRGBA(x, y, blend(col, old, a))
			}
		}
	}
}

// blend 把 src 以 alpha 叠在 dst 上。
func blend(src, dst color.RGBA, alpha float64) color.RGBA {
	a := float64(src.A)/255 * alpha
	if a <= 0 {
		return dst
	}
	return color.RGBA{
		R: uint8(float64(src.R)*a + float64(dst.R)*(1-a)),
		G: uint8(float64(src.G)*a + float64(dst.G)*(1-a)),
		B: uint8(float64(src.B)*a + float64(dst.B)*(1-a)),
		A: 0xFF,
	}
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
