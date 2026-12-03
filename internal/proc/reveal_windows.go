//go:build windows

package proc

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var (
	shell32           = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW = shell32.NewProc("ShellExecuteW")
)

// swShowNormal 是 ShellExecute 的 nShowCmd 参数：正常显示。
const swShowNormal = 1

// shellExecute 调用 ShellExecuteW。
//
// 返回值 > 32 表示成功，<= 32 是 SE_ERR 错误码（见 ShellExecute 文档）。
func shellExecute(verb, file string) error {
	v, err := syscall.UTF16PtrFromString(verb)
	if err != nil {
		return fmt.Errorf("非法动词 %q: %w", verb, err)
	}
	f, err := syscall.UTF16PtrFromString(file)
	if err != nil {
		return fmt.Errorf("非法路径 %q: %w", file, err)
	}
	r, _, _ := procShellExecuteW.Call(
		0, // hwnd
		uintptr(unsafe.Pointer(v)),
		uintptr(unsafe.Pointer(f)),
		0, // lpParameters
		0, // lpDirectory
		uintptr(swShowNormal),
	)
	if r <= 32 {
		return fmt.Errorf("系统拒绝打开（ShellExecute 返回 %d）", r)
	}
	return nil
}

// shellExec 是可注入的 shell 调用入口，单测用它替换掉真实调用，
// 这样测试「目录用 open、文件用 explore」的分支时不会真的弹出资源管理器窗口。
var shellExec = shellExecute

// Reveal 在系统文件资源管理器中打开目录，或定位并选中某个文件。
//
// 为什么不用 `explorer.exe <path>` 命令行：
//
//  1. explorer.exe 是 GUI 程序，再起一个实例时，Windows 会把命令行转发给
//     已有的 explorer 进程；转发失败不会返回任何错误，表现为「点了没反应」。
//  2. 更致命的是启动标志——子进程若带 SW_HIDE（即 proc.Hide 里的
//     HideWindow: true）启动，资源管理器窗口会以**隐藏**方式创建，
//     用户完全看不到任何反馈。这就是「点击项目路径图标打不开文件夹」的真凶。
//
// ShellExecuteW 由 shell 直接处理，不新建 explorer 进程、不受启动标志影响，
// 是系统文档里推荐的「打开文件夹 / 定位文件」方式。
func Reveal(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("路径不存在：%s", path)
		}
		return fmt.Errorf("无法访问路径 %s：%v", path, err)
	}
	if st.IsDir() {
		// open：直接打开这个文件夹窗口。
		return shellExec("open", path)
	}
	// explore：打开文件所在目录，并选中该文件。
	return shellExec("explore", path)
}
