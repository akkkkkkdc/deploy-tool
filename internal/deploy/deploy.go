// Package deploy 实现一键部署流水线。
//
// 流程与旧版保持一致：
//  1. 校验本地项目路径
//  2. 建立 SSH 连接
//  3. Maven 打包
//  4. 定位 Jar 包
//  5. SFTP 上传 Jar
//  6. 生成远程部署记录 deploy.txt
//  7. 校验远程文件
//  8. 执行启动脚本
//  9. 启动探活（可选）：等应用真正起来，并测出启动耗时
package deploy

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deploytool/internal/proc"
	"deploytool/internal/sshx"
	"deploytool/internal/store"
)

// 部署阶段标识，前端据此渲染步骤条。
const (
	// PhasePrepare 本地项目路径预检（还没开始连服务器）。
	PhasePrepare = "prepare"
	PhaseConnect = "connect"
	PhaseMaven    = "maven"
	PhaseFindJar  = "find_jar"
	PhaseUpload   = "upload"
	PhaseRecord   = "record"
	PhaseVerify   = "verify"
	PhaseScript   = "script"
	// PhaseProbe 启动探活：等应用真正起来。
	PhaseProbe = "probe"
	PhaseDone  = "done"
	PhaseFailed = "failed"
)

// Logger 输出一行日志。level 取值：info / cmd / ok / warn / err
type Logger func(level, text string)

// Progress 上报进度百分比与当前阶段。
type Progress func(pct int, phase string)

// Options 一次部署的全部输入。
type Options struct {
	App      store.App
	Password string
	Settings store.Settings

	// HostKeyCheck 校验主机密钥，返回错误表示拒绝连接。
	HostKeyCheck func(fingerprint string) error
	// OnHostKey 首次信任主机密钥时回调，调用方负责持久化。
	OnHostKey func(fingerprint, keyType string)

	Log      Logger
	Progress Progress
}

// Result 部署结果。
type Result struct {
	OK  bool
	Err string
	// Phase 失败时所处的步骤（如 maven / upload）。前端据此把步骤条上
	// 对应的那一步标红，而不是整条重置成未开始的状态。
	Phase string
	// StartupMs 从启动脚本执行完到探活确认应用起来的耗时（毫秒）。
	// 没做探活或探活没通过时为 0。
	StartupMs int64
	// StartupSource 探活的判定来源：log / http / port。
	// 只有 log 表示是应用自己在日志里报告了启动完成（那个耗时才准确）。
	StartupSource string
	// StartupPort 探活判定用的端口（0 = 没拿到端口，例如靠日志或健康检查判定的）。
	StartupPort int
}

// Run 执行部署流程。
func Run(ctx context.Context, opt Options) Result {
	log := opt.Log
	if log == nil {
		log = func(string, string) {}
	}
	progress := opt.Progress
	if progress == nil {
		progress = func(int, string) {}
	}
	// curPhase 记录当前走到了哪一步。失败时一并返回，
	// 前端才能把步骤条上对应的那一步标红（而不是整条重置）。
	curPhase := PhaseConnect
	baseProgress := progress
	progress = func(pct int, phase string) {
		curPhase = phase
		baseProgress(pct, phase)
	}

	app := opt.App
	projectPath := strings.TrimSpace(app.LocalProjectPath)

	// 端口没填就按默认 22 走 —— 和 SaveServer 存库时的处理保持一致，
	// 免得老数据（端口为 0）直接连不上。
	if app.Port <= 0 {
		app.Port = 22
	}

	logf := func(level, format string, a ...any) {
		log(level, fmt.Sprintf(format, a...))
	}

	// 步骤总数：开了启动探活就多一步。
	totalSteps := 6
	if app.ProbeEnabled {
		totalSteps = 7
	}

	// ── 1. 环境预检 ────────────────────────────────────────────────────────
	//
	// 先把「该配的没配 / 配错了」一次性说清楚，再去连服务器。
	//
	// 没有这一步时，新用户（什么都没配）点部署看到的第一个错是
	// 「SSH 连接失败：… 目标计算机积极拒绝」—— 跟"你 JDK 没配"八竿子打不着；
	// 而且一次只报一个问题，用户得改一个、部署一次、又报一个。
	progress(0, PhasePrepare)
	pf := Preflight(app, opt.Settings, opt.Password)
	LogPreflight(log, pf)
	if pf.Failed() {
		return fail(log, progress, curPhase,
			"环境预检未通过：%d 项必须先修正（详见上方清单），改完重新点「部署」即可", pf.Errs)
	}

	// ── 2. 建立 SSH 连接 ───────────────────────────────────────────────────
	progress(5, PhaseConnect)
	logf("info", "正在连接 %s:%d ...", app.IP, app.Port)

	conn, hostKey, err := sshx.Dial(app.IP, app.Port, app.Username, opt.Password,
		15*time.Second, opt.HostKeyCheck)
	if err != nil {
		return fail(log, progress, curPhase, "%s", err.Error())
	}
	defer conn.Close()
	logf("ok", "SSH 连接成功：%s@%s:%d", app.Username, app.IP, app.Port)
	if hostKey.Fingerprint != "" && opt.OnHostKey != nil {
		opt.OnHostKey(hostKey.Fingerprint, hostKey.KeyType)
	}

	// 远端环境顺手看一眼：PATH 里没有 java 时给条提示。
	//
	// 这是提示不是错误 —— 很多部署脚本自己会 export JAVA_HOME，
	// 那时候 java 根本不需要在 PATH 里。
	if out, err := conn.ExecCapture("command -v java 2>/dev/null || which java 2>/dev/null || true"); err == nil {
		if strings.TrimSpace(out) == "" {
			logf("info", "  提示：远端 PATH 里没有 java 命令；若启动脚本里已设置 JAVA_HOME 可忽略这一条")
		}
	}

	// ── 3. Maven 打包 ─────────────────────────────────────────────────────
	if err := ctx.Err(); err != nil {
		return cancelled(log, progress, curPhase)
	}
	progress(12, PhaseMaven)
	logf("info", "[1/%d] Maven 打包中 ...", totalSteps)

	cmd, err := buildMavenCmd(ctx, opt.Settings, app.MavenModule)
	if err != nil {
		return fail(log, progress, curPhase, "%s", err.Error())
	}
	cmd.Dir = projectPath
	cmd.Env = mavenEnv(os.Environ(), opt.Settings.JDKHome)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fail(log, progress, curPhase, "创建 Maven 输出管道失败: %v", err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return fail(log, progress, curPhase, "启动 Maven 失败: %v（请检查全局设置里的 Maven 路径）", err)
	}

	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scan.Scan() {
		if ctx.Err() != nil {
			_ = cmd.Process.Kill()
			return cancelled(log, progress, curPhase)
		}
		line := strings.TrimRight(scan.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		logf("cmd", "  %s", line)
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return cancelled(log, progress, curPhase)
	}
	if waitErr != nil {
		return fail(log, progress, curPhase, "Maven 打包失败（退出码 %v）", waitErr)
	}
	logf("ok", "[1/%d] Maven 打包完成", totalSteps)

	// ── 4. 定位 Jar ────────────────────────────────────────────────────────
	progress(32, PhaseFindJar)
	jarPath, err := findJar(projectPath, app.JarName)
	if err != nil {
		return fail(log, progress, curPhase, "%s", err.Error())
	}
	jarBase := filepath.Base(jarPath)
	logf("info", "[2/%d] 找到 Jar：%s", totalSteps, jarPath)

	// ── 5. 上传 ────────────────────────────────────────────────────────────
	if err := ctx.Err(); err != nil {
		return cancelled(log, progress, curPhase)
	}
	progress(45, PhaseUpload)
	// 远端目录现在属于**应用**：优先用脚本目录，没填就用该应用的远端部署目录。
	// 两者都空意味着 Jar 会被传到根目录，必须挡住。
	scriptDir := app.ShPath
	if strings.TrimSpace(scriptDir) == "" {
		scriptDir = app.ServerPath
	}
	scriptDir = strings.TrimSpace(scriptDir)
	if scriptDir == "" {
		return fail(log, progress, curPhase,
			"未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}
	scriptDir = strings.ReplaceAll(scriptDir, "\\", "/")
	remoteJar := scriptDir + "/" + jarBase

	jarInfo, err := os.Stat(jarPath)
	if err != nil {
		return fail(log, progress, curPhase, "读取 Jar 信息失败: %v", err)
	}
	logf("info", "[3/%d] 上传 Jar（%s）到 %s ...", totalSteps, humanSize(jarInfo.Size()), remoteJar)

	lastPct := -1
	err = conn.Upload(jarPath, remoteJar, func(sent, total int64) {
		if total <= 0 {
			return
		}
		pct := int(float64(sent) / float64(total) * 100)
		if pct/5 != lastPct/5 {
			lastPct = pct
			progress(45+pct/4, PhaseUpload)
			logf("cmd", "  上传进度 %d%% (%s / %s)", pct, humanSize(sent), humanSize(total))
		}
	})
	if err != nil {
		return fail(log, progress, curPhase, "%s", err.Error())
	}
	logf("ok", "[3/%d] Jar 上传完成", totalSteps)

	// ── 6. 生成远程部署记录 ────────────────────────────────────────────────
	progress(60, PhaseRecord)
	scriptArgs := app.ScriptArgs
	if strings.TrimSpace(scriptArgs) == "" {
		scriptArgs = "restart"
	}
	// 部署记录里写清楚这次是怎么起的 —— 没脚本时写「默认启动」。
	startDesc := fmt.Sprintf("%s %s", strings.TrimSpace(app.ShName), scriptArgs)
	if strings.TrimSpace(app.ShName) == "" {
		startDesc = DefaultStartDesc(jarBase)
	}
	record := fmt.Sprintf(
		"部署时间: %s\n应用: %s\nJar: %s\n服务器: %s\n启动方式: %s\n",
		time.Now().Format("2006-01-02 15:04:05"),
		app.Name, jarBase, app.IP, startDesc)
	if err := conn.WriteFile(scriptDir+"/deploy.txt", record); err != nil {
		logf("warn", "写入远程部署记录失败（不影响部署继续）：%v", err)
	} else {
		logf("ok", "[4/%d] 部署记录已生成", totalSteps)
	}

	// ── 7. 校验远程文件 ────────────────────────────────────────────────────
	progress(75, PhaseVerify)
	out, err := conn.ExecCapture(fmt.Sprintf("ls -lh %s", shQuote(remoteJar)))
	if err != nil || strings.TrimSpace(out) == "" {
		logf("warn", "[5/%d] 远程文件校验未通过（%v）", totalSteps, err)
	} else {
		logf("ok", "[5/%d] 服务器文件确认：%s", totalSteps, strings.TrimSpace(out))
	}

	// ── 8. 启动 ────────────────────────────────────────────────────────────
	//
	// 有启动脚本就走脚本；没配脚本就用默认方式直接跑 java -jar。
	// 两种方式都是「后台起、命令立刻返回」，探活才能接着轮询。
	if err := ctx.Err(); err != nil {
		return cancelled(log, progress, curPhase)
	}
	progress(90, PhaseScript)

	shName := strings.TrimSpace(app.ShName)
	var scriptCmd string
	if shName == "" {
		logf("info", "[6/%d] 未配置启动脚本，使用默认启动：%s", totalSteps, DefaultStartDesc(jarBase))
		scriptCmd = defaultStartCmd(scriptDir, jarBase)
	} else {
		logf("info", "[6/%d] 执行 %s %s ...", totalSteps, shName, scriptArgs)
		scriptCmd = fmt.Sprintf("cd %s && sh %s %s", shQuote(scriptDir), shQuote(shName), shQuote(scriptArgs))
	}
	fullCmd := fmt.Sprintf("bash -lc %s", shQuote(scriptCmd))
	logf("cmd", "  $ %s", scriptCmd)

	// 启动之前先记一份远端日志的快照（每个候选文件当时的大小 + 当时的时间）。
	// 探活时据此只读本次启动新写出来的内容 ——
	// 用户脚本用 >> 追加日志时，上一轮的 "Started X in 12 seconds"
	// 还留在文件里，不做偏移就会把旧内容当成本次启动成功的证据。
	//
	// 用户的日志通常在部署目录的子目录里（<部署目录>/logs/），
	// 所以快照扫的是部署目录往下 0~2 层。
	var logSnap LogSnapshot
	if app.ProbeEnabled {
		logSnap = SnapshotRemoteLogs(conn, scriptDir, app.ProbeLog)
		if logSnap.OK {
			logf("info", "  已记录 %d 个远端日志文件的快照（探活时只提取本次新增的内容）", len(logSnap.Files))
		} else {
			logf("warn", "  未能记录远端日志快照，失败时展示的日志可能混着上一轮的内容")
		}
	}

	runErr := conn.RunStream(fullCmd, func(line string) {
		if strings.TrimSpace(line) != "" {
			logf("cmd", "  %s", line)
		}
	})
	if runErr != nil {
		logf("warn", "启动命令返回：%v", runErr)
	}
	logf("ok", "[6/%d] 启动命令执行完成", totalSteps)

	// ── 9. 启动探活 ────────────────────────────────────────────────────────
	//
	// 脚本跑完不代表应用起来了 —— Java 进程往往还要几十秒才真正就绪。
	// 这里等它真的起来（端口开始监听 / 健康检查通过 / 日志自报启动完成），
	// 顺便测出启动耗时；起不来就把远端日志打出来。
	if !app.ProbeEnabled {
		progress(100, PhaseDone)
		logf("ok", "部署完成")
		return Result{OK: true, Phase: PhaseDone}
	}

	if err := ctx.Err(); err != nil {
		return cancelled(log, progress, curPhase)
	}
	progress(95, PhaseProbe)
	logf("info", "[7/%d] 等待应用启动（探活中）...", totalSteps)

	pr := Probe(ctx, conn, ProbeOptions{
		Dir:     scriptDir,
		JarName: jarBase,
		URL:     app.ProbeURL,
		LogFile: app.ProbeLog,
		LogSnap: logSnap,
		Port:    app.ProbePort,
		Log:     log,
	})
	if !pr.Alive {
		showProbeLogs(log, pr, scriptDir)
		return fail(log, progress, PhaseProbe,
			"应用在 %d 次探活后仍未启动：%s（间隔 %s，最长等待约 %s）",
			pr.Attempts, pr.Reason, DefaultProbeInterval,
			time.Duration(pr.Attempts)*DefaultProbeInterval)
	}

	logf("ok", "[7/%d] 应用已启动，探活耗时 %.1f 秒", totalSteps, float64(pr.StartupMs)/1000)
	if pr.LogStartupText != "" {
		logf("ok", "  应用自报的启动耗时：%s", pr.LogStartupText)
	}

	progress(100, PhaseDone)
	logf("ok", "部署完成")
	return Result{OK: true, Phase: PhaseDone, StartupMs: pr.StartupMs, StartupSource: pr.Source, StartupPort: pr.Port}
}

func fail(log Logger, progress Progress, phase, format string, a ...any) Result {
	msg := fmt.Sprintf(format, a...)
	log("err", msg)
	progress(100, PhaseFailed)
	return Result{OK: false, Err: msg, Phase: phase}
}

// showProbeLogs 把**本次部署新写出来的**日志贴到部署日志区。
//
// 关键是"本次"：用户在远端用 >> 追加日志，日志文件里还留着上一轮的内容。
// 直接把整个文件贴出来，用户根本分不清哪几行是这次的问题 ——
// 所以这里只贴快照之后新增的部分，并按文件分开标注。
func showProbeLogs(log Logger, pr ProbeResult, dir string) {
	if len(pr.Logs) == 0 {
		log("err", "  没有在远端找到本次部署写出来的日志")
		log("err", fmt.Sprintf("  （已扫描部署目录 %s 及其下 0~2 层的 *.log / *.out）", dir))
		log("err", "  如果你的启动脚本把输出重定向到了 /dev/null，这里就拿不到内容 ——")
		log("err", "  把脚本里的 `>/dev/null 2>&1` 改成 `> logs/<名字>.log 2>&1` 就能在这里看到了")
		return
	}
	const maxShow = probeLogShow
	for _, lf := range pr.Logs {
		name := strings.TrimPrefix(lf.File, strings.TrimSuffix(dir, "/")+"/")
		if name == lf.File {
			name = lf.File
		}
		shown := lf.Lines
		dropped := 0
		if len(shown) > maxShow {
			dropped = len(shown) - maxShow
			shown = shown[len(shown)-maxShow:]
		}
		if dropped > 0 {
			log("err", fmt.Sprintf("本次部署日志（%s，新增 %d 行，只显示最后 %d 行）：", name, len(lf.Lines), maxShow))
		} else {
			log("err", fmt.Sprintf("本次部署日志（%s，新增 %d 行）：", name, len(lf.Lines)))
		}
		for _, l := range shown {
			log("err", "  "+l)
		}
	}
}

func cancelled(log Logger, progress Progress, phase string) Result {
	log("warn", "部署已取消")
	progress(100, PhaseFailed)
	return Result{OK: false, Err: "部署已取消", Phase: phase}
}

// ─── Maven ───────────────────────────────────────────────────────────────────

// buildMavenCmd 拼出 mvn 命令。
//
// Windows 下 mvn 是 .cmd 批处理，不能被 CreateProcess 直接执行，
// 必须借道 cmd.exe /c call，否则会报 "%1 不是有效的 Win32 应用程序"。
func buildMavenCmd(ctx context.Context, s store.Settings, module string) (*exec.Cmd, error) {
	var exe string
	if strings.TrimSpace(s.MavenHome) != "" {
		exe = filepath.Join(s.MavenHome, "bin", "mvn.cmd")
		if _, err := os.Stat(exe); err != nil {
			exe = filepath.Join(s.MavenHome, "bin", "mvn")
		}
		if _, err := os.Stat(exe); err != nil {
			return nil, fmt.Errorf("Maven 路径无效：%s", s.MavenHome)
		}
	} else {
		exe = "mvn"
	}

	args := []string{"clean", "package", "-DskipTests"}
	if strings.TrimSpace(s.MavenRepo) != "" {
		args = append(args, "-Dmaven.repo.local="+s.MavenRepo)
	}
	if strings.TrimSpace(module) != "" {
		args = append(args, "-pl", module, "-am")
	}

	if runtime.GOOS == "windows" {
		lower := strings.ToLower(exe)
		if strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
			full := append([]string{"/c", "call", exe}, args...)
			cmd := exec.CommandContext(ctx, "cmd.exe", full...)
			// 关键：exe 是 GUI 子系统进程，没有控制台。子进程默认会另开一个
			// 可见的 cmd 黑框，必须显式要求不分配控制台。
			proc.Hide(cmd)
			return cmd, nil
		}
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	proc.Hide(cmd)
	return cmd, nil
}

// mavenEnv 在有 JDK 设置时注入 JAVA_HOME 与 PATH。
func mavenEnv(base []string, jdkHome string) []string {
	jdkHome = strings.TrimSpace(jdkHome)
	if jdkHome == "" {
		return base
	}
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, kv := range base {
		if strings.HasPrefix(strings.ToUpper(kv), "JAVA_HOME=") {
			out = append(out, "JAVA_HOME="+jdkHome)
			replaced = true
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, "JAVA_HOME="+jdkHome)
	}
	sep := string(os.PathListSeparator)
	out = append(out, "PATH="+filepath.Join(jdkHome, "bin")+sep+os.Getenv("PATH"))
	return out
}

// ─── Jar 定位 ────────────────────────────────────────────────────────────────

func findJar(projectPath, jarName string) (string, error) {
	target := filepath.Join(projectPath, "target")
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return "", fmt.Errorf("未找到 target 目录：%s", target)
	}
	if jarName != "" {
		candidate := filepath.Join(target, jarName)
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return "", fmt.Errorf("读取 target 目录失败：%w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(strings.ToLower(name), ".jar") && !strings.Contains(name, "original") {
			return filepath.Join(target, name), nil
		}
	}
	return "", fmt.Errorf("未找到 Jar 包：%s", jarName)
}

// ─── 工具 ────────────────────────────────────────────────────────────────────

// shQuote 用单引号包裹 shell 参数。
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}
