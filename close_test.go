package main

import (
	"errors"
	"testing"
)

// TestClosePrevented 关窗确认的返回值映射。
//
// Wails v2.10.2 的 Windows MessageDialog 忽略自定义 Buttons，
// QuestionDialog 只会弹系统自带的「是/否」，返回值是 "Yes"/"No"/""。
// 映射写反了没有任何编译期或运行期提示 —— 点「否」照样关窗，
// 正在跑的部署就被静默杀掉，正是这项改动要防的事。
func TestClosePrevented(t *testing.T) {
	cases := []struct {
		name   string
		choice string
		err    error
		want   bool // true = 阻止关闭
	}{
		{"点「是」→ 放行，用户明确要中断", "Yes", nil, false},
		{"点「否」→ 拦住，继续部署", "No", nil, true},
		{"按 Esc / 关掉对话框 → 拦住", "", nil, true},
		{"对话框出错 → 拦住", "", errors.New("boom"), true},
		// 别的对话框类型才可能出现的返回值，这里也必须一律拦住
		{"Ok → 拦住", "Ok", nil, true},
		{"Cancel → 拦住", "Cancel", nil, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := closePrevented(c.choice, c.err); got != c.want {
				t.Errorf("closePrevented(%q, %v) = %v，期望 %v", c.choice, c.err, got, c.want)
			}
		})
	}
}
