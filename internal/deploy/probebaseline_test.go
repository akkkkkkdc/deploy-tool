package deploy

import (
	"strings"
	"testing"
)

// TestParseBaselineOutput 基线扫描的输出要能解析出「进程号 + 它占的端口」。
//
// 这份基线是探活的判据：占着端口的进程在基线里 = 部署前就存在的旧进程
// → 本次启动没起来，不能报成功。
func TestParseBaselineOutput(t *testing.T) {
	raw := strings.Join([]string{
		"__BASE__",
		"31001 8809 9500",
		"31002 8802 9127",
		"31003",
		"",
	}, "\n")

	got := parseBaselineOutput(raw)
	if len(got) != 3 {
		t.Fatalf("应当认出 3 个进程，实际 %d：%v", len(got), got)
	}
	if got[0].PID != 31001 {
		t.Errorf("进程号解析不对：%+v", got[0])
	}
	if len(got[0].Ports) != 2 || got[0].Ports[0] != 8809 || got[0].Ports[1] != 9500 {
		t.Errorf("端口解析不对：%v", got[0].Ports)
	}
	if got[1].PID != 31002 || len(got[1].Ports) != 2 {
		t.Errorf("第二个进程解析不对：%+v", got[1])
	}
	// 认不出端口的也要认出来（进程号本身就有用）
	if got[2].PID != 31003 || len(got[2].Ports) != 0 {
		t.Errorf("第三个进程解析不对：%+v", got[2])
	}

	// 基线本身是探活的分界线，进程号一个都不能少
	if len(baselinePIDs(got)) != 3 {
		t.Fatalf("基线应当包含全部进程：%v", baselinePIDs(got))
	}
}

// TestParseBaselineOutputJunk 乱七八糟的输出不能把基线搞脏。
func TestParseBaselineOutputJunk(t *testing.T) {
	raw := "__BASE__\n\nabc\n0\n-1\n12 80 70000\n"
	got := parseBaselineOutput(raw)
	if len(got) != 1 {
		t.Fatalf("只应当认出 1 个进程，实际 %d：%v", len(got), got)
	}
	if got[0].PID != 12 {
		t.Errorf("进程号不对：%+v", got[0])
	}
	if len(got[0].Ports) != 1 || got[0].Ports[0] != 80 {
		t.Errorf("端口应当只留合法的那个：%v", got[0].Ports)
	}
}
