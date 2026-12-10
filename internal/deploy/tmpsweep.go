package deploy

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"deploytool/internal/proc"
)

// 临时目录清扫：把上次异常退出留下的垃圾清掉。
//
// 工具在两处建临时目录：
//
//	%TEMP%\dtw-<pid>-xxxx   打包用的工作副本（整个仓库，几百 MB 起）
//	%TEMP%\dtb-<pid>-xxxx   跨分支时导出的分支副本
//
// 正常路径都会删掉（defer cleanup）。但这些情况会留下垃圾：
//   - 进程被强杀 / 断电；
//   - 打包时 java 进程还占着副本里的文件，Windows 上删不掉；
//   - 打包被取消但子进程没杀干净。
//
// 跑几十次部署就能把 %TEMP% 撑满（用户说过「太占内存」）。
//
// 目录名里带着**创建者的进程号** —— 进程还活着就跳过
// （可能是另一个实例正在用它），进程没了就删。
// 这样不会误删同机其它实例正在用的目录。

// 临时目录名前缀 —— 建目录和清扫两边必须一致。
const (
	tempPrefixWorkCopy = "dtw-"
	tempPrefixBranch   = "dtb-"
)

// SweepStaleTempDirs 清掉已经没有主人进程的那些临时目录。
//
// 返回被删掉的目录路径（给日志用）。删不掉的目录静默跳过 ——
// 清垃圾失败不该影响程序启动。
func SweepStaleTempDirs() []string {
	return sweepTempDirs(os.TempDir())
}

// sweepTempDirs 清指定目录下的孤儿临时目录（拆出来是为了能测）。
func sweepTempDirs(root string) []string {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	removed := []string{}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		pid, ok := tempOwnerPid(e.Name())
		if !ok {
			continue
		}
		// 主人还活着 —— 这目录有人在用（多半是另一个实例正在打包）。
		if proc.PidAlive(pid) {
			continue
		}
		full := filepath.Join(root, e.Name())
		if err := os.RemoveAll(full); err == nil {
			removed = append(removed, full)
		}
	}
	return removed
}

// tempOwnerPid 从临时目录名里解析出创建者的进程号。
//
// 目录名形如 dtw-12345-987654321 —— 中间那段就是进程号。
func tempOwnerPid(name string) (int, bool) {
	for _, prefix := range []string{tempPrefixWorkCopy, tempPrefixBranch} {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := name[len(prefix):]
		i := strings.Index(rest, "-")
		if i <= 0 {
			continue
		}
		pid, err := strconv.Atoi(rest[:i])
		if err != nil || pid <= 0 {
			continue
		}
		return pid, true
	}
	return 0, false
}
