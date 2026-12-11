package deploy

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// 真机验证：中文 Windows 控制台（代码页 936 / GBK）吐出来的字节，
// 经过解码之后要还原成中文，而不是乱码。
//
// 这是用户 12-11 报的「控制台一堆乱码」的根因：
// javac / Maven 在中文 Windows 上按 GBK 输出，工具按 UTF-8 显示。
func TestDecodeRealWindowsConsoleBytes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上跑")
	}
	cmd := exec.Command("cmd.exe", "/c", "chcp 936 >nul & echo \u4e2d\u6587\u6d4b\u8bd5")
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("跑不起来: %v", err)
	}
	raw := strings.TrimRight(string(out), "\r\n")
	if raw == "" {
		t.Skip("没有输出")
	}
	got := decodeConsoleLine([]byte(raw))
	if !strings.Contains(got, "\u4e2d\u6587") {
		t.Fatalf("GBK 控制台输出解码不对: got %q (raw % x)", got, []byte(raw))
	}
}

// 整段输出按同一个编码解 —— 先来 ASCII，再来 GBK，后面的 ASCII 不受影响。
func TestConsoleDecoderStream(t *testing.T) {
	d := &consoleDecoder{}
	if got := d.Decode([]byte("[INFO] Building demo")); got != "[INFO] Building demo" {
		t.Fatalf("第一行不对: %q", got)
	}
	gbk := []byte{0xD6, 0xD0, 0xCE, 0xC4}
	if got := d.Decode(gbk); got != "\u4e2d\u6587" {
		t.Fatalf("GBK 行不对: %q", got)
	}
	if got := d.Decode([]byte("[INFO] BUILD FAILURE")); got != "[INFO] BUILD FAILURE" {
		t.Fatalf("GBK 段之后的 ASCII 行被改坏了: %q", got)
	}
}

// GBK 里有些汉字的字节碰巧是合法 UTF-8。
// 整段判断之后，这种字要解回中文，不能是「ĳ」这种乱码。
func TestConsoleDecoderGBKLooksLikeUTF8(t *testing.T) {
	enc := simplifiedchinese.GBK.NewEncoder()
	raw, err := enc.Bytes([]byte("\u8fd9"))
	if err != nil {
		t.Fatalf("编码: %v", err)
	}
	if !utf8.Valid(raw) {
		t.Skip("这个字在 GBK 里不是合法 UTF-8，测不了这个场景")
	}
	d := &consoleDecoder{}
	// 先用一行非法的 UTF-8 把编码定成 GBK。
	_ = d.Decode([]byte{0xD6, 0xD0})
	got := d.Decode(raw)
	if got != "\u8fd9" {
		t.Fatalf("GBK 里看着像 UTF-8 的字解成了 %q (raw % x)", got, raw)
	}
}
