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
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deploytool/internal/gitx"
	"deploytool/internal/proc"
	"deploytool/internal/sshx"
	"deploytool/internal/store"
)

// 部署阶段标识，前端据此渲染步骤条。
const (
	// PhasePrepare 本地项目路径预检（还没开始连服务器）。
	PhasePrepare = "prepare"
	PhaseConnect = "connect"
	// PhaseBranch 准备分支副本：本地在别的分支上时，
	// 把目标分支的已提交内容导到临时目录再打包。
	//
	// 它是独立的一步，不是「打包」里的一句附注 ——
	// 用户要在控制台里看见导出了什么、导到哪、多久。
	PhaseBranch  = "branch"
	PhaseMaven   = "maven"
	PhaseFindJar = "find_jar"
	PhaseUpload  = "upload"
	PhaseRecord  = "record"
	PhaseVerify  = "verify"
	PhaseScript  = "script"
	// PhaseProbe 启动探活：等应用真正起来。
	PhaseProbe  = "probe"
	PhaseDone   = "done"
	PhaseFailed = "failed"
)

// Logger 输出一行日志。level 取值：info / cmd / ok / warn / err
type Logger func(level, text string)

// Progress 上报进度百分比与当前阶段。
type Progress func(pct int, phase string)

// Mode 一次部署走哪条路径。
type Mode string

const (
	// ModeFull 完整流程：打包 → 上传 → 启动 → 探活。
	ModeFull Mode = "full"
	// ModeUpload 跳过打包，直接把本地 target/ 里现有的 jar 传上去再启动。
	//
	// 改了配置文件、只调了启动参数，或者 jar 已经在 IDEA 里打好时用 ——
	// 不用为了重启一次又跑一遍几分钟的 mvn clean package。
	ModeUpload Mode = "upload"
	// ModeRestart 不打包也不上传，直接执行启动脚本 + 探活。
	//
	// 应用挂了想重启一下、或者只改了远端的启动脚本时用。
	ModeRestart Mode = "restart"
	// ModeRollback 把远端历史里的某个 jar 换回去，再启动 + 探活。
	ModeRollback Mode = "rollback"
)

// jarHistoryDir 远端存放历史 jar 的目录（相对部署目录）。
const jarHistoryDir = ".dt-history"

// jarHistoryKeep 远端最多保留多少个历史 jar。
//
// **只留 1 个**（用户 12-08 定的）：每次覆盖 jar 之前备份一份，更老的备份直接删掉。
//
// 理由：一份 jar 几十上百兆，留 5 份就是几百兆 —— 而且真要回滚，
// 绝大多数情况回退一版就够了（覆盖之前那一版），再往前退很少用得上。
// 保留 1 个时，「回滚到上一版」照样能用；回滚之后没有更早的版本，
// 界面会明说「已经是最早的一版了」。
const jarHistoryKeep = 1

// autoRollbackProbeBudget 自动回滚之后，确认旧版本有没有起来的等待预算。
//
// 比正常探活短：正常探活是 180 秒（大项目启动两分钟很常见），
// 这里只是确认"换回去之后还在不在"，等太久反而挡着用户干活。
const autoRollbackProbeBudget = 45 * time.Second

// RemoteDir 返回这个应用在远端的部署目录。
//
// 优先用脚本目录，没填就用该应用的远端部署目录；两者都空返回空串
// （调用方据此报错——空目录意味着 jar 会被传到根目录，必须挡住）。
func RemoteDir(app store.App) string {
	dir := app.ShPath
	if strings.TrimSpace(dir) == "" {
		dir = app.ServerPath
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	return strings.ReplaceAll(dir, "\\", "/")
}

// JarVersion 远端历史里的一个 jar 版本。
type JarVersion struct {
	// File 文件名（相对 jarHistoryDir）。
	File string `json:"file"`
	// MtimeUnix 修改时间（epoch 秒）。
	MtimeUnix int64 `json:"mtimeUnix"`
	// Size 字节数。
	Size int64 `json:"size"`
	// Current true = 当前跑着的就是这一版。
	//
	// 「回滚到上一版」要跳过它 —— 否则连点两次还是回到同一个文件。
	Current bool `json:"current"`
}

// Options 一次部署的全部输入。
type Options struct {
	App      store.App
	Settings store.Settings

	// Auth 连接远端用的凭据（密码 / 私钥 / 私钥口令）。
	Auth sshx.Auth

	// Mode 走哪条路径；空串按 ModeFull 处理。
	Mode Mode
	// RollbackVersion Mode 为 rollback 时要换回去的历史 jar 文件名。
	RollbackVersion string

	// HostKeyCheck 校验主机密钥，返回错误表示拒绝连接。
	HostKeyCheck func(fingerprint string) error
	// OnHostKey 首次信任主机密钥时回调，调用方负责持久化。
	OnHostKey func(fingerprint, keyType string)

	Log      Logger
	Progress Progress

	// OnDiag 打包失败时回调一次，把诊断结论（失败阶段、错误位置、知识点）交给上层。
	//
	// 上层（桌面端）拿它渲染一张「构建失败诊断」卡片 ——
	// Maven 输出动辄几千行，光在日志里翻太慢（用户 12-11）。
	OnDiag func(*BuildDiag)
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
	// RolledBack 这次部署失败后**已经自动回滚**了。
	//
	// 调用方拿它把部署历史标成「已回滚」——
	// 用户回看历史时得知道线上现在跑的是哪一版。
	RolledBack bool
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
	//
	// lastPct 记住出事那一步的进度值：失败时进度条**停在**这里，
	// 不推到 100% —— 推满的红色进度条看起来像「跑完了」。
	curPhase := PhaseConnect
	curPct := 0
	baseProgress := progress
	progress = func(pct int, phase string) {
		if phase == PhaseFailed {
			// pct < 0 是 fail()/cancelled() 发来的「停在当前进度」信号。
			if pct < 0 {
				pct = curPct
			}
			baseProgress(pct, PhaseFailed)
			return
		}
		curPhase = phase
		curPct = pct
		baseProgress(pct, phase)
	}

	app := opt.App
	projectPath := strings.TrimSpace(app.LocalProjectPath)

	// 端口没填就按默认 22 走 —— 和 SaveServer 存库时的处理保持一致，
	// 免得老数据（端口为 0）直接连不上。
	if app.Port <= 0 {
		app.Port = 22
	}

	mode := opt.Mode
	if mode == "" {
		mode = ModeFull
	}
	// needsBuild 只在完整部署时才打包；needsLocalJar 表示要用本地的 jar。
	needsBuild := mode == ModeFull
	needsLocalJar := mode == ModeFull || mode == ModeUpload

	// jarBase 是远端 jar 的文件名（不含目录）。
	//
	// 提前算出来：自动回滚、取消提示都要用它，
	// 而它必须比「定位 Jar」那一步更早可用。
	jarBase := filepath.Base(strings.TrimSpace(app.JarName))

	// 自动回滚的决策依据。
	//
	// 默认关（要在「设置」里显式打开）—— 见 autorollback.go 里的三条硬约束：
	// 用户取消不动线上、没备份不回滚、只重启 / 回滚模式不回滚。
	rollbackPolicy := RollbackPolicy{
		Enabled: opt.Settings.AutoRollback,
		Mode:    mode,
	}

	// jarReplaced 记下「远端的 jar 已经被换掉了」。
	//
	// 用户中途取消时用它提示一句：jar 已经换掉了，不是"什么都没发生"。
	// 注意这跟"有没有备份成功"是两件事 —— 备份失败时 jar 照样被换了，
	// 只是没法自动换回去，所以提示要分开说。
	jarReplaced := false

	logf := func(level, format string, a ...any) {
		log(level, fmt.Sprintf(format, a...))
	}

	// cancelDeploy 取消一次部署。
	//
	// 取消 = 用户说「别碰这台机器了」，所以**绝不自动回滚**：
	// 自动回滚会改 jar、重启进程，正好跟用户的意图相反。
	// 但如果 jar 已经换掉了，要说清楚 —— 否则用户以为服务器还停在旧版本。
	cancelDeploy := func() Result {
		if jarReplaced {
			if rollbackPolicy.BackupVersion != "" {
				logf("warn", "已取消部署。注意：远端的 %s 已经被换成了新版（备份版本 %s 还留在 %s 目录里），需要的话可以在「其它部署方式 → 回滚到指定版本」里换回去",
					jarBase, rollbackPolicy.BackupVersion, jarHistoryDir)
			} else {
				logf("warn", "已取消部署。注意：远端的 %s 已经被换成了新版（这次没备份成功，没法直接换回去），请自行确认线上跑的是哪一版",
					jarBase)
			}
		}
		return cancelled(log, progress, curPhase)
	}

	// 步骤总数按**实际会走的步数**算 —— 只重启时不该显示「[3/7]」。
	totalSteps := 3 // 记录 / 校验 / 启动
	if needsBuild {
		totalSteps++
	}
	if needsLocalJar {
		totalSteps += 2 // 定位 + 上传
	}
	if mode == ModeRollback {
		totalSteps++
	}
	if app.ProbeEnabled {
		totalSteps++
	}

	// 分支副本要不要做，先问清楚 —— 步骤条上有没有这一步，取决于它。
	//
	// 这里只判断不导出（导出要花几秒到几十秒），而且判断的结果同时决定
	// 「步骤总数」：跨分支打包比同分支多一步。
	plan := branchPlan{}
	if needsBuild {
		plan = planBranchBuild(app, projectPath, opt.Settings.BuildInPlace)
		if plan.NeedExport || plan.NeedCopy {
			totalSteps++
		}
	}

	step := 0
	next := func() int { step++; return step }

	// ── 1. 环境预检 ────────────────────────────────────────────────────────
	//
	// 先把「该配的没配 / 配错了」一次性说清楚，再去连服务器。
	//
	// 没有这一步时，新用户（什么都没配）点部署看到的第一个错是
	// 「SSH 连接失败：… 目标计算机积极拒绝」—— 跟"你 JDK 没配"八竿子打不着；
	// 而且一次只报一个问题，用户得改一个、部署一次、又报一个。
	progress(0, PhasePrepare)
	pf := Preflight(app, opt.Settings, opt.Auth, mode)
	LogPreflight(log, pf)
	if pf.Failed() {
		return fail(log, progress, curPhase,
			"环境预检未通过：%d 项必须先修正（详见上方清单），改完重新点「部署」即可", pf.Errs)
	}

	// ── 2. Maven 打包（只有完整部署才走） ─────────────────────────────────
	//
	// SSH 连接**故意推迟到上传前**再建（见下面第 4 步）。
	// Maven 打包可能跑好几分钟，这期间 SSH 通道完全空闲，
	// 防火墙 / NAT 普遍 60 秒空闲就掐连接 —— 先连上再干等，
	// 除了白占一条连接，还会在「准备上传」时莫名其妙报错。
	// buildPath 是 Maven 实际打包的目录，也是打完 jar 后去哪儿找 jar 的地方。
	//
	// 默认是**就地打包**：不选分支/选的就是当前分支/不是仓库 → 直接在工作目录里跑；
	// 选了别的分支 → 导出该分支的已提交内容到临时目录。
	// 设置里关掉「就地打包」就退回旧行为（复制工作目录到临时副本），
	// 好处是不跟 IDE 抢同一个 target/。
	buildPath := projectPath

	if needsBuild {
		if err := ctx.Err(); err != nil {
			return cancelDeploy()
		}

		// 分支副本是**独立的一步**。
		//
		// 用户在控制台里能看见：本地在哪个分支、这次打的是哪个分支、
		// 副本导到哪、多久 —— 而不是一句混在 Maven 输出里的附注。
		if plan.NeedExport {
			progress(6, PhaseBranch)
			logf("info", "[%d/%d] 准备分支副本：本地 %s → 目标 %s（用该分支已提交的内容）",
				next(), totalSteps, plan.Current, plan.Target)
			if sha := gitx.CommitOf(projectPath, plan.Target); sha != "" {
				logf("info", "  目标分支当前指向的提交：%s", sha)
			}
			t0 := time.Now()
			bp, cleanup, err := applyBranchPlan(projectPath, plan, logf)
			if err != nil {
				return fail(log, progress, curPhase, "%s", err.Error())
			}
			defer cleanup()
			buildPath = bp
			logf("ok", "  分支副本就绪：%s（耗时 %.1f 秒）", bp, time.Since(t0).Seconds())
			logf("info", "  本次打出来的包 = 「%s」分支**已提交**的内容 —— "+
				"你在本地还没提交的改动不会进到包里", plan.Target)
		} else if plan.NeedCopy {
			progress(6, PhaseBranch)
			// 读分支时的毛病（不是仓库 / 没装 git）要说一声 ——
			// 用户会好奇"我明明选了分支，怎么没用上"。
			if plan.Warn != "" {
				logf("warn", "  %s", plan.Warn)
			}
			logf("info", "[%d/%d] %s", next(), totalSteps, plan.Reason)
			t0 := time.Now()
			bp, cleanup, err := applyBranchPlan(projectPath, plan, logf)
			if err != nil {
				return fail(log, progress, curPhase, "%s", err.Error())
			}
			defer cleanup()
			buildPath = bp
			logf("ok", "  工作副本就绪：%s（耗时 %.1f 秒）", bp, time.Since(t0).Seconds())
			logf("info", "  本次打出来的包 = 你当前工作目录的内容（**含还没提交的改动**）；"+
				"打包在副本里做，你的 target/ 不会被清掉，也不跟 IDE 抢同一个目录")
		} else {
			logBranchPlan(plan, logf)
			// 就地打包：说清楚它会动你的 target/ —— 不然用户发现 IDE 里的
			// class 没了会以为工具把工程搞坏了。
			logf("info", "  打包在你自己的工作目录里做：target/ 会被重新生成"+
				"（IDE 开着的话会看到它重新编译一遍）")
		}

		progress(12, PhaseMaven)
		logf("info", "[%d/%d] Maven 打包中（%s）…", next(), totalSteps, mavenModeDesc(opt.Settings))

		cmd, err := buildMavenCmd(ctx, opt.Settings, app.MavenModule)
		if err != nil {
			return fail(log, progress, curPhase, "%s", err.Error())
		}
		cmd.Dir = buildPath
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
		cancelled := false
		// 最近若干行输出 —— 打包失败时用来提炼「到底哪错了」。
		//
		// 只留最近的：Maven 的错误总是在最后面，前面几万行 INFO 没有用。
		var tail []string
		// 解码器：整段输出按同一个编码解（UTF-8 还是 GBK，见 consoleenc.go）。
		dec := &consoleDecoder{}
		for scan.Scan() {
			if ctx.Err() != nil {
				cancelled = true
				break
			}
			// 中文 Windows 上 javac 的报错是 GBK 字节 —— 不解码就是一片乱码
			// （用户 12-11 贴了一屏「ĳЩ�����ļ�ʹ�û」）。
			line := strings.TrimRight(dec.Decode(scan.Bytes()), "\r")
			if strings.TrimSpace(line) == "" {
				continue
			}
			logf("cmd", "  %s", line)
			tail = append(tail, line)
			if len(tail) > buildLogTailLines {
				tail = tail[len(tail)-buildLogTailKeep:]
			}
		}
		if cancelled {
			// 取消时这三件事缺一不可：
			//  1. 杀**整棵进程树** —— Maven 那条命令实际是 cmd.exe 拉起来的
			//     java，只杀 cmd.exe 的话 java 会活下来继续吃 CPU，
			//     而且还占着副本目录里的文件（Windows 上被占用的文件删不掉）；
			//  2. 把管道剩下的内容抽干 —— 否则读协程永远阻塞在 scan 上面；
			//  3. 一定要 Wait —— 不回收的话进程变僵尸，句柄也一直占着。
			proc.KillTree(cmd)
			_, _ = io.Copy(io.Discard, stdout)
			_ = cmd.Wait()
			return cancelDeploy()
		}
		waitErr := cmd.Wait()
		if ctx.Err() != nil {
			return cancelDeploy()
		}
		if waitErr != nil {
			// 提炼失败原因：几千行 Maven 输出压成「哪一阶段、哪个文件第几行、怎么改」。
			if d := AnalyzeBuildFailure(tail); d != nil {
				if opt.OnDiag != nil {
					opt.OnDiag(d)
				}
				for _, l := range d.Format() {
					logf("err", "%s", l)
				}
				return fail(log, progress, curPhase, "Maven 打包失败：%s（详见上方「构建失败诊断」）", d.Summary())
			}
			return fail(log, progress, curPhase, "Maven 打包失败（退出码 %v）", waitErr)
		}
		logf("ok", "[%d/%d] Maven 打包完成", step, totalSteps)
	}

	// ── 3. 定位 Jar ────────────────────────────────────────────────────────
	var jarPath string
	if needsLocalJar {
		progress(32, PhaseFindJar)
		// 打包时 jar 落在「实际打包的那个目录」里 —— 跨分支打包时那是临时导出的
		// 分支副本，不是用户的工作目录。只上传不打包（upload 模式）时没有分支副本，
		// buildPath 就是项目路径本身。
		p, err := findJar(buildPath, app.JarName)
		if err != nil {
			return fail(log, progress, curPhase, "%s", err.Error())
		}
		jarPath = p
		jarBase = filepath.Base(jarPath)
		logf("info", "[%d/%d] 找到 Jar：%s", next(), totalSteps, jarPath)
	}

	// ── 4. 建立 SSH 连接 ───────────────────────────────────────────────────
	//
	// 放在这里而不是最开始：Maven 打包期间连接是纯空闲的，
	// 防火墙 / NAT 很容易把它掐掉。放到上传前再建，
	// 连接建好立刻就要用，中间不隔空闲期（之后还有 keepalive 兜底）。
	if err := ctx.Err(); err != nil {
		return cancelDeploy()
	}
	progress(40, PhaseConnect)
	logf("info", "正在连接 %s:%d ...", app.IP, app.Port)

	conn, hostKey, err := sshx.Dial(app.IP, app.Port, app.Username, opt.Auth,
		15*time.Second, opt.HostKeyCheck)
	if err != nil {
		return fail(log, progress, curPhase, "%s", err.Error())
	}
	defer conn.Close()
	logf("ok", "SSH 连接成功：%s@%s:%d", app.Username, app.IP, app.Port)
	if hostKey.Fingerprint != "" && opt.OnHostKey != nil {
		opt.OnHostKey(hostKey.Fingerprint, hostKey.KeyType)
	}

	// ── 4.1 远端部署目录 ──────────────────────────────────────────────────
	//
	// 远端目录现在属于**应用**：优先用脚本目录，没填就用该应用的远端部署目录。
	// 两者都空意味着 Jar 会被传到根目录，必须挡住。
	scriptDir := RemoteDir(app)
	if scriptDir == "" {
		return fail(log, progress, curPhase,
			"未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}
	remoteJar := scriptDir + "/" + jarBase

	// ── 4.2 远端实况：磁盘 / 端口 / Java ───────────────────────────────────
	//
	// 「磁盘满了」和「端口被别人占了」是部署失败最常见的两条原因，
	// 而且**在上传之前就能看出来** —— 早一秒知道，少白等三分钟探活。
	//
	// 采集只起一个远端进程（十几条命令塞在同一个脚本里）。
	facts, portCheck, _ := CollectRemoteFacts(ctx, conn, scriptDir, app.ProbePort)
	// 「远端 PATH 里没有 java」这条提示去掉了（用户 12-08）——
	// 启动脚本里自己 export JAVA_HOME 是常态，这条在大多数机器上都是噪音。
	if facts.DiskTotalMB > 0 {
		mount := facts.DiskMount
		if mount == "" {
			mount = scriptDir
		}
		logf("info", "  远端磁盘：%s 剩余 %d MB / 共 %d MB（已用 %d%%）",
			mount, facts.DiskFreeMB, facts.DiskTotalMB, facts.DiskPercent)
		if facts.DiskFreeMB < 512 {
			logf("warn", "  远端磁盘只剩 %d MB —— 部署前建议先清理，否则上传可能失败", facts.DiskFreeMB)
		}
	}
	if portCheck.InUse {
		logf("warn", "  端口 %d 已经被占用（%s）—— 启动前请确认旧进程已经停掉",
			portCheck.Port, portCheck.Listener)
	}

	// ── 4.3 自动回滚 ──────────────────────────────────────────────────────
	//
	// 把远端换回覆盖前备份的那一版。startCmd 非空时顺便重新启动一次。
	//
	// 只可能在「换过 jar 之后失败」时触发 —— 还原点就是覆盖前备份的那一版。
	autoRollback := func(startCmd string) (bool, string) {
		if reason := rollbackPolicy.Reason(); reason != "" {
			return false, reason
		}
		logf("err", "  正在自动回滚到备份版本 %s ...", rollbackPolicy.BackupVersion)
		if err := restoreRemoteJar(ctx, conn, scriptDir, jarBase, rollbackPolicy.BackupVersion); err != nil {
			return false, fmt.Sprintf("自动回滚失败：%v", err)
		}
		logf("ok", "  已把 %s 换回备份版本 %s", jarBase, rollbackPolicy.BackupVersion)
		if strings.TrimSpace(startCmd) == "" {
			return true, ""
		}

		// 日志快照要在重启**之前**取 —— 否则探活会把重启后的内容当成"本次新增"。
		var snap LogSnapshot
		var rbBaseline []int
		if app.ProbeEnabled {
			snap = SnapshotRemoteLogs(ctx, conn, scriptDir, app.ProbeLog)
			// 同理，同名进程的基线也要在重启之前取 ——
			// 否则回滚后探活会把"重启前就还活着的旧进程"当成本次启动的进程。
			if base, berr := CaptureAppBaseline(ctx, conn, scriptDir, jarBase); berr == nil {
				rbBaseline = baselinePIDs(base)
			}
		}
		logf("info", "  正在用回滚后的版本重新启动 ...")
		if err := conn.RunStreamCtx(ctx, startCmd, func(line string) {
			if strings.TrimSpace(line) != "" {
				logf("cmd", "  %s", line)
			}
		}, 0); err != nil {
			return true, fmt.Sprintf("已回滚，但重新启动失败：%v", err)
		}
		logf("ok", "  回滚后的版本已重新执行启动命令")

		// 回滚之后确认一下旧版本是不是真起来了。
		//
		// 这一步很关键：如果旧版本也起不来，说明问题不在新 jar 上
		//（配置、端口、数据库…），用户得知道。
		if app.ProbeEnabled {
			logf("info", "  正在确认回滚后的版本是否启动（最多等 %d 秒）...", int(autoRollbackProbeBudget.Seconds()))
			pr2 := Probe(ctx, conn, ProbeOptions{
				Dir:          scriptDir,
				JarName:      jarBase,
				URL:          app.ProbeURL,
				LogFile:      app.ProbeLog,
				LogSnap:      snap,
				Port:         app.ProbePort,
				BaselinePIDs: rbBaseline,
				Budget:       autoRollbackProbeBudget,
				// 回滚后的确认本来就只等 45 秒（有意压短的），
				// 观察期也跟着压短 —— 免得回滚这一步拖成一分钟。
				// 仍然是真观察：进程退了照样判失败。
				SettleWindow: 15,
				Log:          log,
			})
			if pr2.Alive {
				logf("ok", "  回滚后的版本已启动成功")
			} else {
				logf("err", "  回滚后的版本也没起来：%s —— 说明问题可能不在新 jar 上", pr2.Reason)
				return true, "回滚后的版本也没启动成功"
			}
		}
		return true, ""
	}

	// failDeploy 收尾一次失败的部署：需要的话先自动回滚。
	//
	// 只有开了「部署失败自动回滚」才会尝试回滚；没开的时候行为跟以前完全一样。
	failDeploy := func(startCmd, phase, format string, a ...any) Result {
		rolledBack := false
		note := ""
		if rollbackPolicy.Enabled {
			ok, n := autoRollback(startCmd)
			rolledBack = ok
			note = n
			if !ok {
				logf("warn", "  没有自动回滚：%s", n)
			}
		}
		msg := fmt.Sprintf(format, a...)
		log("err", msg)
		if rolledBack {
			msg += "（已自动回滚到备份版本）"
			if note != "" {
				msg += "：" + note
			}
		}
		progress(-1, PhaseFailed)
		return Result{OK: false, Err: msg, Phase: phase, RolledBack: rolledBack}
	}

	// ── 5. 上传 / 回滚 ─────────────────────────────────────────────────────
	if err := ctx.Err(); err != nil {
		return cancelDeploy()
	}

	// uploaded 记下这次上传的本地摘要与大小，校验步骤要拿它跟远端比。
	// 只重启 / 回滚没有本地副本，这两项保持零值 —— 校验时只做存在性检查。
	var uploaded sshx.Digest
	var uploadedSize int64

	switch {
	case mode == ModeRollback:
		progress(45, PhaseUpload)
		if err := restoreRemoteJar(ctx, conn, scriptDir, jarBase, opt.RollbackVersion); err != nil {
			return fail(log, progress, curPhase, "回滚失败：%v", err)
		}
		logf("ok", "[%d/%d] 已回滚到历史版本 %s", next(), totalSteps, opt.RollbackVersion)

	case needsLocalJar:
		progress(45, PhaseUpload)
		jarInfo, err := os.Stat(jarPath)
		if err != nil {
			return fail(log, progress, curPhase, "读取 Jar 信息失败: %v", err)
		}
		// 覆盖之前先把远端现有的 jar 存一份进历史 —— 回滚全靠它。
		// 存不上不影响部署继续，只是回滚时会少一个版本。
		backup, err := archiveRemoteJar(ctx, conn, scriptDir, jarBase)
		if err != nil {
			logf("warn", "  备份远端旧 jar 失败（不影响部署继续，回滚会少一个版本）：%v", err)
		} else if backup != "" {
			// 记住还原点 —— 部署失败时自动回滚要换回的就是它。
			rollbackPolicy.BackupVersion = backup
			logf("ok", "  已备份远端旧 jar：%s", backup)
		}
		logf("info", "[%d/%d] 上传 Jar（%s）到 %s ...", next(), totalSteps, humanSize(jarInfo.Size()), remoteJar)

		lastPct := -1
		// 上传时顺手算本地校验和：后面跟远端的比对，
		// 才能发现「大小一样但内容被截断/损坏」。
		digest, err := conn.UploadWithDigest(jarPath, remoteJar, func(sent, total int64) {
			if total <= 0 {
				return
			}
			pct := int(float64(sent) / float64(total) * 100)
			// 每 10% 报一次：原来 5% 会在小 jar 上刷出 20 条进度日志，
			// 真正有用的是「大概传到哪了」，10 条足够。
			if pct/10 != lastPct/10 {
				lastPct = pct
				progress(45+pct/4, PhaseUpload)
				logf("cmd", "  上传进度 %d%% (%s / %s)", pct, humanSize(sent), humanSize(total))
			}
		})
		if err != nil {
			// 上传失败 → 远端的 jar 可能已经被写坏 → 交给 failDeploy 决定要不要回滚。
			return failDeploy("", curPhase, "%s", err.Error())
		}
		uploaded = digest
		uploadedSize = jarInfo.Size()
		// jar 已经换成新的了 —— 这一刻起，取消部署也要提醒用户一句。
		jarReplaced = true
		logf("ok", "[%d/%d] Jar 上传完成", step, totalSteps)

	default:
		// 只重启：远端什么都不用动。
		logf("info", "只重启模式：跳过打包与上传，直接执行启动脚本")
	}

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
		logf("ok", "[%d/%d] 部署记录已生成", next(), totalSteps)
	}

	// ── 7. 校验远程文件 ────────────────────────────────────────────────────
	//
	// 以前这里跑的是 `ls -lh`：多起一个远端进程，而且只能看大小，
	// 传输被截断（大小刚好对不上或文件损坏）根本发现不了。
	// 现在分两层：SFTP stat 比精确字节数 + 远端算校验和跟本地比。
	progress(75, PhaseVerify)
	verifyOK := verifyRemoteJar(ctx, conn, remoteJar, uploaded, uploadedSize, log, next(), totalSteps)
	if !verifyOK && (mode == ModeFull || mode == ModeUpload) {
		// 传坏了还接着启动是必然起不来 —— 停在这里。
		// 自动回滚（如果开了）会把远端换回覆盖前的那一版。
		return failDeploy("", curPhase, "上传到服务器的文件校验不通过，已停止部署")
	}

	// ── 8. 启动 ────────────────────────────────────────────────────────────
	//
	// 有启动脚本就走脚本；没配脚本就用默认方式直接跑 java -jar。
	// 两种方式都是「后台起、命令立刻返回」，探活才能接着轮询。
	if err := ctx.Err(); err != nil {
		return cancelDeploy()
	}
	progress(90, PhaseScript)

	shName := strings.TrimSpace(app.ShName)
	var scriptCmd string
	if shName == "" {
		logf("info", "[%d/%d] 未配置启动脚本，使用默认启动：%s", next(), totalSteps, DefaultStartDesc(jarBase))
		scriptCmd = defaultStartCmd(scriptDir, jarBase)
	} else {
		// 这里用 next() 而不是 step：校验那一步现在也会占一个编号，
		// 不消费的话「执行脚本」会和「校验」显示同一个序号。
		logf("info", "[%d/%d] 执行 %s %s ...", next(), totalSteps, shName, scriptArgs)
		scriptCmd = fmt.Sprintf("cd %s && sh %s %s", shQuote(scriptDir), shQuote(shName), shQuote(scriptArgs))
	}
	fullCmd := fmt.Sprintf("bash -lc %s", shQuote(scriptCmd))
	logf("cmd", "  $ %s", scriptCmd)

	// 启动之前先记下"现在就已经在跑的同名进程"。
	//
	// 用途：探活时把"这次新起的进程"和"上次留下的旧进程"分开。
	// 旧进程还占着服务端口时，新版本绑不上端口、起来就退 ——
	// 那时候端口确实在监听，但占着它的是老进程，不能算本次启动成功。
	var baseline []int
	if app.ProbeEnabled {
		base, berr := CaptureAppBaseline(ctx, conn, scriptDir, jarBase)
		if berr != nil {
			logf("warn", "  没能记下部署前的同名进程（探活判定会放宽一些）：%v", berr)
		} else if len(base) > 0 {
			baseline = baselinePIDs(base)
			logf("info", "  部署前已经有 %d 个同名进程在跑（PID %s）", len(base), pidsText(baseline))
			// 这里**不再**逐个提示「PID xxx 正在占用端口 …，启动脚本必须先把它停掉」
			// （用户 12-10：那句提示会误导 —— 一台服务器上可能同时跑着同一个项目的
			// 多个分支，那些 PID 根本不该停，用户分不清就不敢动）。
			//
			// 端口到底被谁占着，探活时会给结论：
			// 占着的是部署前就存在的旧进程 → 判失败并说明；
			// 是别的程序 → 判失败并说明。
			// 基线本身仍然记着（探活靠它分新旧进程），只是不再啰嗦。
		}
	}

	// 启动之前先记一份远端日志的快照（每个候选文件当时的大小 + 当时的时间）。
	// 探活时据此只读本次启动新写出来的内容 ——
	// 用户脚本用 >> 追加日志时，上一轮的 "Started X in 12 seconds"
	// 还留在文件里，不做偏移就会把旧内容当成本次启动成功的证据。
	//
	// 用户的日志通常在部署目录的子目录里（<部署目录>/logs/），
	// 所以快照扫的是部署目录往下 0~2 层。
	var logSnap LogSnapshot
	if app.ProbeEnabled {
		logSnap = SnapshotRemoteLogs(ctx, conn, scriptDir, app.ProbeLog)
		if logSnap.OK {
			logf("info", "  已记录 %d 个远端日志文件的快照（探活时只提取本次新增的内容）", len(logSnap.Files))
		} else {
			logf("warn", "  未能记录远端日志快照，失败时展示的日志可能混着上一轮的内容")
		}
	}

	runErr := conn.RunStreamCtx(ctx, fullCmd, func(line string) {
		if strings.TrimSpace(line) != "" {
			logf("cmd", "  %s", line)
		}
	}, 0)
	if runErr != nil {
		logf("warn", "启动命令返回：%v", runErr)
	}
	logf("ok", "[%d/%d] 启动命令执行完成", step, totalSteps)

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
		return cancelDeploy()
	}
	progress(95, PhaseProbe)
	logf("info", "[%d/%d] 等待应用启动（探活中）...", next(), totalSteps)

	budget := probeBudget(app.ProbeTimeoutSec)
	pr := Probe(ctx, conn, ProbeOptions{
		Dir:          scriptDir,
		JarName:      jarBase,
		URL:          app.ProbeURL,
		LogFile:      app.ProbeLog,
		LogSnap:      logSnap,
		Port:         app.ProbePort,
		BaselinePIDs: baseline,
		Budget:       budget,
		Log:          log,
	})
	if !pr.Alive {
		showProbeLogs(log, pr, scriptDir)
		// 探活没通过 → 应用没起来 → 自动回滚（如果开了）会把旧版本换回去并重启。
		return failDeploy(fullCmd, PhaseProbe,
			"等了 %s（探活 %d 次，预算 %s）应用仍未启动：%s",
			(time.Duration(pr.StartupMs) * time.Millisecond).Round(time.Second),
			pr.Attempts, budget, pr.Reason)
	}

	logf("ok", "[%d/%d] 应用已启动，探活耗时 %.1f 秒", step, totalSteps, float64(pr.StartupMs)/1000)
	if pr.LogStartupText != "" {
		logf("ok", "  应用自报的启动耗时：%s", pr.LogStartupText)
	}

	progress(100, PhaseDone)
	logf("ok", "部署完成")
	return Result{OK: true, Phase: PhaseDone, StartupMs: pr.StartupMs, StartupSource: pr.Source, StartupPort: pr.Port}
}

// fail 收尾一次失败的部署。
//
// 进度条发 -1：Run 里的 progress 包装会把它换回「出事那一步」的进度值，
// 而不是 100%。推满的红色进度条看起来像「跑完了」，会误导人。
func fail(log Logger, progress Progress, phase, format string, a ...any) Result {
	msg := fmt.Sprintf(format, a...)
	log("err", msg)
	progress(-1, PhaseFailed)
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
	progress(-1, PhaseFailed)
	return Result{OK: false, Err: "部署已取消", Phase: phase}
}

// probeBudget 把应用配置里的「探活超时秒数」换算成探活的时间预算。
//
// 0 / 负数 / 明显离谱的值（超过 1 小时，多半是手滑）都退回默认值。
func probeBudget(sec int) time.Duration {
	if sec <= 0 || sec > 3600 {
		return DefaultProbeBudget
	}
	return time.Duration(sec) * time.Second
}

// ─── Maven ───────────────────────────────────────────────────────────────────

const (
	// buildLogTailLines 打包失败时保留多少行输出用来诊断。
	buildLogTailLines = 6000
	// buildLogTailKeep 超过上限时保留最近多少行。
	buildLogTailKeep = 4000
)

// mavenArgs 拼出 Maven 的参数。
//
// 开关的默认值见 store.mavenDefaults —— 这里只管按开关拼。
func mavenArgs(s store.Settings, module string) []string {
	var args []string
	if s.MavenBatch {
		// 批处理模式：去掉 ANSI 颜色码和进度条。日志干净，传输量也小一大截。
		args = append(args, "-B")
	}
	if s.MavenOffline {
		args = append(args, "-o")
	}
	if s.MavenParallel {
		args = append(args, "-T", "1C")
	}
	if !s.MavenIncremental {
		args = append(args, "clean")
	}
	args = append(args, "package")
	if s.MavenSkipTestCompile {
		// 比 -DskipTests 更彻底：连测试源码都不编译。
		//
		// **默认关**，因为两者并不等价 —— 工程里只要有 maven-jar-plugin 的
		// test-jar goal，或者某个模块只有测试代码，target/test-classes 不存在
		// 就会让构建直接失败（Directory target/test-classes not found）。
		// 确认自己的工程不产出 test-jar 的用户可以在设置里打开。
		args = append(args, "-Dmaven.test.skip=true")
	} else {
		args = append(args, "-DskipTests")
	}
	if strings.TrimSpace(s.MavenRepo) != "" {
		args = append(args, "-Dmaven.repo.local="+s.MavenRepo)
	}
	if strings.TrimSpace(module) != "" {
		args = append(args, "-pl", module, "-am")
	}
	return args
}

// mavenModeDesc 把当前生效的构建模式说成一句话，写进部署日志 ——
// 用户出问题排查时能一眼看出这次是增量还是全量。
func mavenModeDesc(s store.Settings) string {
	if s.MavenIncremental {
		return "增量构建（跳过 clean）"
	}
	return "全量构建（clean）"
}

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

	args := mavenArgs(s, module)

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

// ─── 分支打包 ────────────────────────────────────────────────────────────────

// branchPlan 这次打包要在哪个目录里做。
//
// 判断和准备分成两步：判断很便宜（读一次 git 分支），准备很贵
// （导出分支要几秒到几十秒；复制工作目录要几秒）。步骤条上要不要多出
// 「临时副本」这一格，取决于判断的结果，所以判断必须发生在部署开始之前。
type branchPlan struct {
	// NeedExport 这次要不要用 git archive 把目标分支导到临时目录。
	//
	// 只有「选的分支跟本地当前分支不一样」时才需要。
	NeedExport bool
	// NeedCopy 这次要不要把当前工作目录复制到临时目录。
	//
	// 没指定分支、选的就是当前分支、或者这个目录不是 Git 仓库时用它 ——
	// 打包在副本里做，**不碰用户的工作目录**（免得跟 IDE 抢 target/）。
	NeedCopy bool
	// Current 本地当前分支（读得到才有值）。
	Current string
	// Target 目标分支 —— 应用里配的那个。
	Target string
	// Reason 为什么这么准备（说给用户听的一句话）。
	Reason string
	// Warn 读分支时出的问题（不是仓库 / 没装 git）—— 不拦人，只是说一声。
	Warn string
}

// planBranchBuild 判断这次打包要在哪儿做。
//
// 只判断，不准备。任何读不到的情况都退回「直接在当前工作目录打包」，绝不拦着用户部署。
//
// inPlace 为 true（设置里的「就地打包」，默认）：没指定分支 / 选的就是当前分支 /
// 不是 Git 仓库 → **直接在用户的工作目录里打包**，不复制临时副本。
// 用户 12-10 的原话：「我就用的本地分支……这不是浪费时间吗，直接打包啊干嘛要复制」。
//
// inPlace 为 false（设置里的「临时副本」）：复制当前工作目录到临时副本再打包 ——
// 好处是**不碰用户的工作目录**（不跟 IDE 抢同一个 target/，
// 也不会把 IDE 刚编出来的 class clean 掉）。
//
// **跨分支两种模式都一样**：选了别的分支就必须导出到临时目录，
// 否则打出来的是当前分支的包 —— 那就不是用户要的东西了。
func planBranchBuild(app store.App, projectPath string, inPlace bool) branchPlan {
	p := branchPlan{Target: strings.TrimSpace(app.Branch)}
	if p.Target == "" {
		if inPlace {
			p.Reason = "未指定部署分支，直接在当前工作目录打包（含你本地没提交的改动）。"
			return p
		}
		p.Reason = "未指定部署分支，复制当前工作目录到临时副本后打包（含你本地没提交的改动）。"
		p.NeedCopy = true
		return p
	}
	cur, err := gitx.CurrentBranch(projectPath)
	if err != nil {
		// 不是仓库 / 没装 git —— 选不了分支而已，不该拦人。
		// 这时打的是**当前工作目录的内容**，不是目标分支 —— 说明里要说清楚，
		// 否则用户会以为「我明明选了分支」。
		p.Warn = fmt.Sprintf("读不到分支信息（%v），改用当前工作目录的内容打包", err)
		if inPlace {
			p.Reason = "读不到分支信息，直接在当前工作目录打包（这次**不会**按「" + p.Target + "」分支打包）。"
			return p
		}
		p.Reason = "读不到分支信息，复制当前工作目录到临时副本后打包（这次**不会**按「" + p.Target + "」分支打包）。"
		p.NeedCopy = true
		return p
	}
	p.Current = cur
	if cur == p.Target {
		if inPlace {
			p.Reason = "本地就在「" + p.Target + "」分支上，直接在当前工作目录打包（含你本地没提交的改动）。"
			return p
		}
		p.Reason = "本地就在「" + p.Target + "」分支上，复制当前工作目录到临时副本后打包（含你本地没提交的改动）。"
		p.NeedCopy = true
		return p
	}
	p.NeedExport = true
	p.Reason = "把「" + p.Target + "」分支的已提交内容导出到临时目录后打包（你的工作目录一点不动）。"
	return p
}

// applyBranchPlan 按计划准备打包目录，返回该目录与清理函数。
//
// 两种准备方式：
//   - NeedExport：git archive 导出目标分支的已提交内容；
//   - NeedCopy：复制当前工作目录（含未提交的改动）。
//
// 两种都在临时目录里做 —— 用户的工作目录一点没动，
// 不会再跟 IDE 抢同一个 target/。
func applyBranchPlan(projectPath string, plan branchPlan, logf func(level, format string, a ...any)) (string, func(), error) {
	noop := func() {}
	switch {
	case plan.NeedExport:
		dir, cleanup, err := gitx.ExportBranch(projectPath, plan.Target)
		if err != nil {
			return "", noop, err
		}
		// 临时目录删不掉（部署中途取消、maven 的 java 子进程还占着文件）时
		// 说一声 —— 不然 %TEMP% 里会越积越多。
		return dir, func() {
			if err := cleanup(); err != nil {
				logf("warn", "临时目录没删干净（%v）：%s", err, dir)
			}
		}, nil
	case plan.NeedCopy:
		dir, cleanup, err := CopyWorkTree(projectPath, logf)
		if err != nil {
			return "", noop, err
		}
		return dir, func() {
			if err := cleanup(); err != nil {
				logf("warn", "临时目录没删干净（%v）：%s", err, dir)
			}
		}, nil
	default:
		return projectPath, noop, nil
	}
}

// resolveBuildDir 决定 Maven 在哪个目录里跑，返回该目录与清理函数。
//
// inPlace 为 true（默认）：没指定分支 / 选的就是当前分支 / 不是 Git 仓库时
// **就在用户自己的工作目录里跑** —— 不复制临时副本，省掉复制几百 MB 的时间，
// 产物跟以前完全一样（含你本地没提交的改动）。
//
// inPlace 为 false：把当前工作目录复制到临时副本再打包 ——
// 好处是**不碰用户的工作目录**：不切分支、不 stash、不碰 .git，
// 正在改的东西原样保留，也不会跟 IDE 抢同一个 target/（默认的全量构建会先 clean 掉 target/）。
//
// 跨分支（选了别的分支）两种模式都一样：git archive 导出该分支的已提交内容。
// 这正是用户问的那个场景：「本地在 B 分支改东西，程序里选了 A 分支，
// 能不能打出 A 分支的 jar？」—— 能，而且不用先把本地切过去。
func resolveBuildDir(app store.App, projectPath string, inPlace bool, logf func(level, format string, a ...any)) (string, func(), error) {
	plan := planBranchBuild(app, projectPath, inPlace)
	logBranchPlan(plan, logf)
	return applyBranchPlan(projectPath, plan, logf)
}

// logBranchPlan 把「为什么不用分支副本」说给用户听。
//
// 不用分支副本时也要说一句 —— 用户会好奇「我明明选了分支，怎么没导」，
// 沉默会让人以为功能没生效。
func logBranchPlan(plan branchPlan, logf func(level, format string, a ...any)) {
	if plan.Warn != "" {
		logf("warn", "  %s", plan.Warn)
	}
	if plan.Reason != "" {
		logf("info", "  %s", plan.Reason)
	}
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
