package deploy

import (
	"fmt"
	"path/filepath"
	"strings"
)

// DefaultStartDesc 描述「没配启动脚本时」默认用哪种方式启动（给日志和部署记录用）。
func DefaultStartDesc(jar string) string {
	return "默认启动 java -jar " + strings.TrimSpace(jar)
}

// defaultStartCmd 没有启动脚本时的默认启动命令。
//
// 干三件事：
//
//  1. 停掉同名 Jar 的旧进程
//     不停的话，重新部署会变成两个进程抢同一个端口，新起的那个直接起不来。
//     （用户自己的启动脚本里也是先 stop 再 start，行为保持一致。）
//  2. nohup 后台跑 java -jar
//     必须后台 —— 脚本/命令要立刻返回，探活才能接着轮询等应用就绪。
//  3. 输出写进 nohup.out
//     探活默认就读部署目录里最近修改的 nohup.out / *.log，
//     所以起不来时日志里能直接看到远端的报错。
//
// 命令里刻意不用单引号：外层 shQuote 会用单引号包住整条命令，
// 内层再用单引号就得层层转义，日志里也没法看。
func defaultStartCmd(dir, jar string) string {
	dir = strings.TrimSpace(dir)
	jar = strings.TrimSpace(jar)
	if dir == "" {
		dir = "."
	}

	stopOld := fmt.Sprintf(
		`ps -ef 2>/dev/null | grep -F -- "%s" | grep -v grep | tr -s " " | cut -d" " -f2 | while read p; do kill -9 $p 2>/dev/null; done;`,
		jar)

	// java 优先用 PATH 里的；PATH 里没有就退到 JAVA_HOME；
	// 都没有就先写着 "java"，让 java 自己报一句人话（而不是 shell 报 command not found）。
	findJava := `JAVA_BIN=$(command -v java 2>/dev/null); ` +
		`if [ -z "$JAVA_BIN" ] && [ -n "$JAVA_HOME" ]; then JAVA_BIN="$JAVA_HOME/bin/java"; fi; ` +
		`if [ -z "$JAVA_BIN" ]; then JAVA_BIN=java; fi;`

	logFile := filepath.ToSlash(filepath.Join(dir, "nohup.out"))
	start := fmt.Sprintf(`nohup "$JAVA_BIN" -jar "%s" > "%s" 2>&1 &`, jar, logFile)

	return fmt.Sprintf("cd %s && %s %s %s", shQuote(dir), stopOld, findJava, start)
}
