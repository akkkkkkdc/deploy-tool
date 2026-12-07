// Package wintask 让部署结果在 Windows 任务栏上直接看得见。
//
// 场景：点完「部署」就去干别的了，过一分钟想起还没动静。
// 界面被压在后面，看不见日志，只能来回切窗口。
//
// 这里只做一件事：任务栏按钮**闪烁**（FlashWindowEx + FLASHW_TIMERNOFG），
// 一直闪到窗口被点开为止，正好是"有未读结果"的信号。
//
// **不碰窗口图标。** 以前会把图标换成绿勾 / 红叉，等用户点开窗口再换回去，
// 但"换回去"这一步实机上一直不可靠，图标会永久挂在任务栏和标题栏上。
// 所以彻底去掉：闪烁本身就够用，图标永远是程序自己的。
package wintask

// State 部署结果状态 —— 只用来决定"要不要闪"。
type State int

const (
	// StateIdle 无结果：不闪。
	//
	// 部署进行中、部署被取消，都归到这里 ——
	// 取消不是失败，不该给一个"有未读结果"的闪烁。
	StateIdle State = iota
	// StateSuccess 部署成功：任务栏闪烁。
	StateSuccess
	// StateFailed 部署失败：任务栏闪烁。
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
