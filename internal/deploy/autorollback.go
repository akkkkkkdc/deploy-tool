package deploy

import (
	"strings"
)

// RollbackPolicy 决定「部署失败之后要不要自动回滚」。
//
// 竞品里 april-updater 就是这么做的：备份旧 jar → 上传 → 重启 → 轮询健康检查，
// **任一步失败就自动把旧 jar 换回去**。本工具之前只有"人点一下才回滚"，
// 而「部署完发现起不来」恰恰是最需要机器兜底的场景 —— 人这时往往在开会。
//
// 三条硬约束（都是踩过坑才定下来的）：
//
//  1. **默认关**。自动回滚会动线上的 jar 和进程，必须由用户显式打开。
//  2. **用户主动取消 → 不回滚**。取消的意思是"别碰这台机器了"，
//     自动回滚却会改 jar、重启进程 —— 正好跟用户的意图相反。
//     （这种情况只提示"远端 jar 已经被换掉了"，让用户自己决定。）
//  3. **没备份过就不回滚**。回滚要有还原点；没有还原点时无从谈起，
//     也绝不能拿别的东西凑数。
type RollbackPolicy struct {
	// Enabled 用户在「设置」里打开的开关（默认关）。
	Enabled bool
	// Mode 这次的部署模式。
	Mode Mode
	// BackupVersion 覆盖之前备份下来的历史版本名（空 = 没有可回滚的备份）。
	BackupVersion string
	// Canceled 用户中途点了取消。
	Canceled bool
}

// Should 要不要自动回滚。
func (p RollbackPolicy) Should() bool {
	return p.Reason() == ""
}

// Reason 给出「为什么（不）自动回滚」。
//
// 返回空串 = 要回滚；返回非空 = 不回滚，理由就是这个字符串
// （直接打给用户看）。
func (p RollbackPolicy) Reason() string {
	if !p.Enabled {
		return "设置里没有打开「部署失败自动回滚」"
	}
	if p.Canceled {
		return "用户主动取消了部署，不动线上"
	}
	if strings.TrimSpace(p.BackupVersion) == "" {
		return "没有备份可回滚（远端之前没有这个 jar，或备份失败）"
	}
	switch p.Mode {
	case ModeFull, ModeUpload:
		// 这两种模式真的换了远端的 jar —— 换上去起不来就得换回来。
		return ""
	case ModeRestart:
		// 没换 jar，回滚等于把版本退回去 —— 越修越旧。
		return "只重启模式没有换 jar，不需要回滚"
	case ModeRollback:
		// 回滚本身就失败了，再自动回滚是"回滚的回滚"，越搞越乱。
		return "回滚模式失败，再自动回滚只会更乱"
	default:
		return "未知的部署模式，不自动回滚"
	}
}
