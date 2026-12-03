//go:build !windows

package proc

import (
	"fmt"
	"os"
	"os/exec"
)

// Reveal 在系统文件管理器中打开目录，或定位并选中某个文件（非 Windows 实现）。
func Reveal(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("路径不存在：%s", path)
		}
		return fmt.Errorf("无法访问路径 %s：%v", path, err)
	}
	dir := path
	if !st.IsDir() {
		dir = "file://" + path
	}
	return exec.Command("xdg-open", dir).Start()
}
