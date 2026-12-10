package deploy

import (
	"strings"
	"testing"
)

// TestDefaultStartCmd 没配启动脚本时的默认启动命令，必须包含这三件事：
// 停旧进程、后台起、日志写进 nohup.out。
func TestDefaultStartCmd(t *testing.T) {
	cmd := defaultStartCmd("/opt/app", "demo.jar")

	// ① 先 cd 到远端部署目录
	if !strings.Contains(cmd, "cd '/opt/app'") {
		t.Errorf("应当先 cd 到部署目录，实际：%s", cmd)
	}
	// ② 停掉同名 Jar 的旧进程
	if !strings.Contains(cmd, "kill -9") {
		t.Errorf("应当停掉旧进程，实际：%s", cmd)
	}
	if !strings.Contains(cmd, "demo.jar") {
		t.Errorf("应当按 Jar 名找旧进程，实际：%s", cmd)
	}
	// ③ nohup 后台启动
	if !strings.Contains(cmd, "nohup") || !strings.Contains(cmd, `&`) {
		t.Errorf("应当用 nohup 后台启动，实际：%s", cmd)
	}
	if !strings.Contains(cmd, "-jar") {
		t.Errorf("应当用 java -jar 启动，实际：%s", cmd)
	}
	// ④ 输出写进 nohup.out —— 探活默认读的就是这个文件
	if !strings.Contains(cmd, "/opt/app/nohup.out") {
		t.Errorf("应当把输出写进部署目录的 nohup.out，实际：%s", cmd)
	}
	// ⑤ java 找不到时退到 JAVA_HOME
	if !strings.Contains(cmd, "JAVA_HOME") {
		t.Errorf("应当支持 JAVA_HOME 兜底，实际：%s", cmd)
	}
}

// TestDefaultStartCmdNoSingleQuote 内层不能出现单引号 ——
// 外层 shQuote 会用单引号把整条命令包起来，内层再出现单引号就转义不动了。
func TestDefaultStartCmdNoSingleQuote(t *testing.T) {
	cmd := defaultStartCmd("/opt/app", "demo.jar")
	body := strings.TrimPrefix(cmd, "cd '/opt/app' && ")
	if strings.Contains(body, "'") {
		t.Errorf("内层命令不应再出现单引号，实际：%s", body)
	}
}

// TestDefaultStartDesc 默认启动的描述，出现在日志和部署记录里。
func TestDefaultStartDesc(t *testing.T) {
	got := DefaultStartDesc("demo.jar")
	if !strings.Contains(got, "java -jar") || !strings.Contains(got, "demo.jar") {
		t.Errorf("描述不对：%q", got)
	}
}

// TestDefaultStartCmdScopedToDeployDir 停旧进程时**只停这个部署目录里的那个**。
//
// 用户 12-10 提的：一台服务器上可能同时跑着同一个项目的多个分支
// （不同目录、不同端口）。老写法是「按 jar 名全服务器 kill」——
// 别的分支的 jar 同名时会被一起停掉，那不是这个部署该管的事。
func TestDefaultStartCmdScopedToDeployDir(t *testing.T) {
	cmd := defaultStartCmd("/opt/app", "demo.jar")

	// 用 /proc 认每个进程的工作目录
	if !strings.Contains(cmd, "[ -d /proc ]") {
		t.Errorf("应当按 /proc 判断有没有 procfs：%s", cmd)
	}
	if !strings.Contains(cmd, `_cwd=$(readlink "$_d/cwd" 2>/dev/null)`) {
		t.Errorf("应当读进程的工作目录：%s", cmd)
	}
	// 工作目录在别处的要跳过（除非命令行里带着这个部署目录）
	if !strings.Contains(cmd, `[ "$_cwd" != "$_dir" ]`) {
		t.Errorf("应当跳过工作目录在别处的进程：%s", cmd)
	}
	if !strings.Contains(cmd, `grep -qF -- "$_dir/"`) {
		t.Errorf("命令行里带着部署目录的仍要停：%s", cmd)
	}
	// 但旧进程还是得停 —— 否则新实例绑不上端口
	if !strings.Contains(cmd, `kill -9`) {
		t.Errorf("还是要停旧进程：%s", cmd)
	}
}
