// Package wintask 让部署结果在 Windows 任务栏上直接看得见。
//
// 场景：点完「部署」就去干别的了，过一分钟想起还没动静。
// 界面被压在后面，看不见日志，只能来回切窗口。
//
// 这里做两件事：
//   - 任务栏图标**闪烁**（FlashWindowEx + FLASHW_TIMER）：
//     系统会一直闪到窗口被点开为止，正好是"有未读结果"的信号。
//   - 窗口图标**换成状态色**：绿勾 = 成功，红叉 = 失败。
//     光靠闪烁分不出成功还是失败，得靠图标颜色。
//
// 图标是运行时用 Go 画出来的（不依赖磁盘上的 .ico 文件，
// 单文件 exe 才带得走）。
package wintask

// State 部署结果状态。
type State int

const (
	// StateIdle 无结果：保持原始图标，也不闪烁。
	//
	// 部署进行中、部署被取消，都归到这里 ——
	// 取消不是失败，不该给一个红色的叉。
	StateIdle State = iota
	// StateSuccess 部署成功：绿色对勾 + 闪烁。
	StateSuccess
	// StateFailed 部署失败：红色叉 + 闪烁。
	StateFailed
)

// String 状态名，给日志用。
func (s State) String() string {
	switch s {
	case StateSuccess:
		return "成功"
	case StateFailed:
		return "失败"
	default:
		return "空闲"
	}
}
