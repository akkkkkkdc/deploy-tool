// trayprobe 是一个一次性的验证程序：确认托盘图标在**真实桌面**上能挂上去。
//
// 它不弹任何窗口（用 -H windowsgui 链接成 GUI 程序），只把结果写进日志文件。
// 用完即删。
package main

import (
	"fmt"
	"os"
	"time"

	"deploytool/internal/tray"
)

func main() {
	logPath := os.Getenv("DEPLOYTOOL_TRAY_PROBE_LOG")
	if logPath == "" {
		logPath = os.TempDir() + `\dt_tray_probe.log`
	}
	f, err := os.Create(logPath)
	if err != nil {
		return
	}
	defer f.Close()

	fmt.Fprintf(f, "probe start %s\n", time.Now().Format("15:04:05.000"))
	ok := tray.Start(tray.Options{
		Tooltip:   "托盘探针",
		OnShow:    func() { fmt.Fprintf(f, "onShow\n") },
		OnHistory: func() { fmt.Fprintf(f, "onHistory\n") },
		OnQuit:    func() { fmt.Fprintf(f, "onQuit\n") },
	})
	fmt.Fprintf(f, "tray.Start -> %v\n", ok)
	fmt.Fprintf(f, "tray.Ready -> %v\n", tray.Ready())

	// 挂 4 秒就撤掉 —— 只是让托盘图标短暂出现一下，确认布局对不对。
	time.Sleep(4 * time.Second)
	tray.Stop()
	fmt.Fprintf(f, "stopped\n")
}
