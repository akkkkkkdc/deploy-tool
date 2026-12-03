package main

import (
	"fmt"
	"os"
	"time"
)

// procStart 近似进程启动时刻（包初始化时）。
var procStart = time.Now()

// benchEnabled 通过环境变量开启基准日志，避免影响正常使用的性能。
func benchEnabled() bool { return os.Getenv("DEPLOYTOOL_BENCH") != "" }

// benchLog 把带相对耗时的日志写入 DEPLOYTOOL_BENCH 指定的文件。
func benchLog(format string, a ...any) {
	if !benchEnabled() {
		return
	}
	path := os.Getenv("DEPLOYTOOL_BENCH")
	msg := fmt.Sprintf("[bench +%7.1fms] %s\n",
		float64(time.Since(procStart).Microseconds())/1000.0,
		fmt.Sprintf(format, a...))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.WriteString(msg)
	_ = f.Close()
}
