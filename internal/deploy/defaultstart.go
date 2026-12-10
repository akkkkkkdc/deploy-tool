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
//  1. 停掉**这个部署目录里的**旧进程
//     不停的话，重新部署会变成两个进程抢同一个端口，新起的那个直接起不来。
//     （用户自己的启动脚本里也是先 stop 再 start，行为保持一致。）
//
//     **只停工作目录就是本部署目录的那个进程** —— 用户 12-10 提的：
//     一台服务器上可能同时跑着同一个项目的多个分支（不同目录、不同端口），
//     老写法「按 jar 名全服务器杀」会把别的分支一起停掉。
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

	// 停旧进程 —— 只停跑在**当前目录**（也就是部署目录）里的那个。
	//
	// 判定两条：
	//   - 命令行里带着这个 jar；
	//   - 工作目录就是这个部署目录（认不出工作目录时，看命令行里有没有部署目录）。
	//
	// 认得出工作目录、但工作目录在别处的 —— 那是别的部署
	// （多半是同一个项目的别的分支），**不动它**。
	//
	// 没有 /proc 的机器（少见）退回老写法：按 jar 名停。
	//
	// 部署目录从 pwd 拿 —— 命令本身就是 `cd <部署目录> && ...`，
	// 这样就不用把路径再拼一遍（省掉引号转义的麻烦）。
	stopOld := fmt.Sprintf(`{
  _jar="%s"
  _dir=$(pwd)
  _realdir=$(readlink -f "$_dir" 2>/dev/null)
  if [ -d /proc ]; then
    for _d in /proc/[0-9]*; do
      [ -r "$_d/comm" ] || continue
      read -r _c < "$_d/comm" 2>/dev/null
      case "$_c" in java*) ;; *) continue ;; esac
      tr "\0" " " < "$_d/cmdline" 2>/dev/null | grep -qF -- "$_jar" || continue
      _cwd=$(readlink "$_d/cwd" 2>/dev/null)
      if [ -n "$_cwd" ] && [ "$_cwd" != "$_dir" ] && [ "$_cwd" != "$_realdir" ]; then
        tr "\0" " " < "$_d/cmdline" 2>/dev/null | grep -qF -- "$_dir/" || continue
      fi
      _p=${_d#/proc/}
      kill -9 "$_p" 2>/dev/null
    done
  else
    ps -ef 2>/dev/null | grep -F -- "$_jar" | grep -v grep | tr -s " " | cut -d" " -f2 | while read p; do kill -9 $p 2>/dev/null; done
  fi
};`, jar)

	// java 优先用 PATH 里的；PATH 里没有就退到 JAVA_HOME；
	// 都没有就先写着 "java"，让 java 自己报一句人话（而不是 shell 报 command not found）。
	findJava := `JAVA_BIN=$(command -v java 2>/dev/null); ` +
		`if [ -z "$JAVA_BIN" ] && [ -n "$JAVA_HOME" ]; then JAVA_BIN="$JAVA_HOME/bin/java"; fi; ` +
		`if [ -z "$JAVA_BIN" ]; then JAVA_BIN=java; fi;`

	logFile := filepath.ToSlash(filepath.Join(dir, "nohup.out"))
	start := fmt.Sprintf(`nohup "$JAVA_BIN" -jar "%s" > "%s" 2>&1 &`, jar, logFile)

	return fmt.Sprintf("cd %s && %s %s %s", shQuote(dir), stopOld, findJava, start)
}
