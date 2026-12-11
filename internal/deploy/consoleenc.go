package deploy

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// ─── 本地命令输出的编码 ──────────────────────────────────────────────────────
//
// 用户 12-11：控制台里一堆乱码（「ĳЩ�����ļ�ʹ�û」）。
//
// 根因：中文 Windows 上 javac / Maven 的报错是 **GBK** 字节，
// 我们把原始字节塞进 Go string 再 JSON 发给前端时，非法 UTF-8 字节
// 会被 JSON 编码器替换成 U+FFFD —— 于是中文全变成了问号。
//
// 这里做两件事：
//  1. 判断输出到底是 UTF-8 还是 GBK；
//  2. 按判断结果把字节解成能看的文字。
//
// 关键点：**按整段输出判断**，不是按行判断。
//
// GBK 里有些汉字的字节碰巧是合法的 UTF-8 序列（比如「这」= C4 B3，
// 在 UTF-8 里是 U+0133「ĳ」）。逐行判断的话，碰上只含这种字的行就会解错；
// 整段判断则稳得多 —— 一段输出只用一种编码。

// consoleDecoder 按整段输出判断编码的解码器。
//
// 零值可用。判断之前按 UTF-8 处理；一旦遇到非法 UTF-8 的字节，
// 就认定这段输出是 GBK，之后每行都按 GBK 解。
type consoleDecoder struct {
	// gbk true = 这段输出是 GBK。
	gbk bool
	// decided true = 已经下过结论（不再改判）。
	decided bool
}

// Decode 解一行输出（原始字节）。
func (d *consoleDecoder) Decode(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if !d.decided {
		if utf8.Valid(b) {
			// 先当 UTF-8，但不下结论 —— 后面可能冒出 GBK 行。
			return string(b)
		}
		d.gbk = true
		d.decided = true
	}
	if d.gbk {
		if s, ok := decodeGBK(b); ok {
			return s
		}
	}
	// 实在解不出来：按 UTF-8 尽力而为，至少不会把后面的行带崩。
	return strings.ToValidUTF8(string(b), "�")
}

// decodeConsoleLine 解一行输出（新建一个解码器，单行用）。
func decodeConsoleLine(b []byte) string {
	var d consoleDecoder
	return d.Decode(b)
}

// decodeGBK 按 GBK / GB18030 解码一段字节。解不出来返回 false。
func decodeGBK(b []byte) (string, bool) {
	if out, err := simplifiedchinese.GBK.NewDecoder().Bytes(b); err == nil {
		return string(out), true
	}
	if out, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b); err == nil {
		return string(out), true
	}
	return "", false
}

// decodeConsoleBlock 解一整段输出（一次性拿到整块字节时用）。
func decodeConsoleBlock(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var d consoleDecoder
	text := string(raw)
	lines := strings.Split(text, "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimRight(d.Decode([]byte(ln)), "\r")
	}
	return strings.Join(lines, "\n")
}
