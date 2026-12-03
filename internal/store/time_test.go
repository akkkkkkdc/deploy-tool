package store

import (
	"testing"
	"time"
)

// TestToLocalTime 库里存的是 UTC，读出来必须转成本地时区。
//
// 这个 bug 很隐蔽：deploy_history.deployed_at 用的是 SQLite 的 CURRENT_TIMESTAMP，
// 它返回 UTC。直接显示的话，东八区看起来就是「凌晨 3 点部署的」。
func TestToLocalTime(t *testing.T) {
	in := "2026-12-03 01:48:57"
	want := time.Date(2026, 12, 3, 1, 48, 57, 0, time.UTC).Local().Format("2006-01-02 15:04:05")
	got := toLocalTime(in)
	if got != want {
		t.Fatalf("UTC 转本地错误: got=%q want=%q", got, want)
	}
}

// TestToLocalTimeEmpty 空值原样返回。
func TestToLocalTimeEmpty(t *testing.T) {
	if got := toLocalTime("   "); got != "" {
		t.Fatalf("空值应当返回空串，实际 %q", got)
	}
}

// TestToLocalTimeInvalid 解析不了的原样返回，不能变成空串把历史弄丢。
func TestToLocalTimeInvalid(t *testing.T) {
	if got := toLocalTime("不是时间"); got != "不是时间" {
		t.Fatalf("无法解析时应当原样返回，实际 %q", got)
	}
}

// TestToLocalTimeRFC3339 兼容带时区信息的格式。
func TestToLocalTimeRFC3339(t *testing.T) {
	in := "2026-12-03T01:48:57Z"
	want := time.Date(2026, 12, 3, 1, 48, 57, 0, time.UTC).Local().Format("2006-01-02 15:04:05")
	if got := toLocalTime(in); got != want {
		t.Fatalf("RFC3339 转本地错误: got=%q want=%q", got, want)
	}
}
