package deploy

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"deploytool/internal/gitx"
	"deploytool/internal/sshx"
	"deploytool/internal/store"
)

// 预检问题的级别。跟前端日志的等级一一对应（info / ok / warn / err）。
const (
	// LevelErr 必须修正 —— 不改部署必然失败。
	LevelErr = "err"
	// LevelWarn 大概率有问题，但可能有别的解释。
	LevelWarn = "warn"
	// LevelInfo 只是提醒。
	LevelInfo = "info"
	// LevelOk 已确认可用（给用户一个"这项没问题"的确定感）。
	LevelOk = "ok"
)

// Issue 预检发现的一条问题。
type Issue struct {
	// Level 见上面的常量。
	Level string
	// Title 一句话说清是什么问题。
	Title string
	// Detail 补充信息（具体路径、具体值）。
	Detail string
	// Fix 告诉用户去哪里改、改成什么。空表示不需要用户动手。
	Fix string
}

// PreflightResult 预检结果。
type PreflightResult struct {
	Issues   []Issue
	Errs     int
	Warnings int
}

// Failed 有必须修正的问题。
func (r PreflightResult) Failed() bool { return r.Errs > 0 }

// Preflight 在连服务器之前把「该配的没配 / 配错了」一次性找出来。
//
// 为什么要有这一步：
//
//	没有预检时，环境没配好的新用户点部署，第一个看到的错是
//	「SSH 连接失败：… 目标计算机积极拒绝」—— 跟"你 JDK 没配"八竿子打不着。
//	而且一次只报一个，用户得改一个、部署一次、又报一个。
//
//	预检把全部问题一次列清楚，用户改一次就好。
//
// 原则：**空配置不等于错误**。JDK / Maven 路径留空是合法的（用系统 PATH 里的），
// 只有"配了但路径无效"或者"系统 PATH 里也找不到"才是硬错误。
//
// mode 决定查什么：只重启 / 回滚根本不碰本地工程，
// 这时候还去挑「本地项目路径不存在」的毛病就是纯添乱。
func Preflight(app store.App, s store.Settings, auth sshx.Auth, mode Mode) PreflightResult {
	var res PreflightResult

	// needsLocal 这次会用到本地工程（打包或定位 jar）。
	needsLocal := mode == "" || mode == ModeFull || mode == ModeUpload
	// needsBuild 这次真的会跑 Maven。
	needsBuild := mode == "" || mode == ModeFull

	add := func(level, title, detail, fix string) {
		res.Issues = append(res.Issues, Issue{Level: level, Title: title, Detail: detail, Fix: fix})
		switch level {
		case LevelErr:
			res.Errs++
		case LevelWarn:
			res.Warnings++
		}
	}

	// ── 1. 应用自身配置 ──────────────────────────────────────────────────
	if strings.TrimSpace(app.Name) == "" {
		add(LevelErr, "应用名称为空", "", "在应用配置里填写应用名称")
	}

	if app.ServerID <= 0 || strings.TrimSpace(app.IP) == "" {
		add(LevelErr, "应用没有关联服务器", "", "在应用配置里选择这台应用所属的服务器")
	} else {
		if app.Port <= 0 {
			// 没填端口不是致命问题 —— SaveServer 一律存 22，这里也按 22 走。
			add(LevelWarn, "服务器端口未填写，将使用默认端口 22", "（"+app.ServerName+"）",
				"在「编辑服务器」里填写真实的 SSH 端口")
		}
		if strings.TrimSpace(app.Username) == "" {
			add(LevelErr, "服务器用户名为空", "（"+app.ServerName+"）",
				"在「编辑服务器」里填写登录用户名")
		}
		// 密码和私钥是两种认证方式，有任意一种就能连上 ——
		// 两种都没有才是问题。
		if auth.Empty() {
			add(LevelErr, "服务器没有可用凭据（密码或私钥）", "（"+app.ServerName+"）",
				"在「编辑服务器」里重新填写密码，或改用私钥认证")
		}
	}

	if strings.TrimSpace(app.JarName) == "" {
		add(LevelErr, "Jar 包名未填写", "", "在应用配置里填写「Jar 包名」")
	}
	if strings.TrimSpace(app.ShName) == "" {
		// 不是错误 —— 没脚本就用默认启动（java -jar）。
		add(LevelInfo, "未填写启动脚本，将使用默认启动："+DefaultStartDesc(app.JarName), "",
			"想自己控制 start / stop / status 就填「启动脚本」；顶栏的「脚本模板」按钮里有一份带说明的参考")
	}

	if !needsLocal {
		// 只重启 / 回滚不碰本地工程，剩下的检查全都不用做。
		return res
	}

	// ── 2. 本地项目路径 ──────────────────────────────────────────────────
	proj := strings.TrimSpace(app.LocalProjectPath)
	switch {
	case proj == "":
		add(LevelErr, "本地项目路径未填写", "",
			"在应用配置里填写「本地项目路径」，要指向本机上的 Maven 工程目录")
	default:
		st, err := os.Stat(proj)
		switch {
		case err != nil:
			add(LevelErr, "本地项目路径不存在", "："+proj,
				"在应用配置里把「本地项目路径」改成本机实际存在的目录")
		case !st.IsDir():
			add(LevelErr, "本地项目路径不是一个目录", "："+proj,
				"在应用配置里把「本地项目路径」改成工程目录")
		default:
			if p, err := os.Stat(filepath.Join(proj, "pom.xml")); err != nil || p.IsDir() {
				add(LevelErr, "本地项目路径下没有 pom.xml", "："+proj,
					"确认这是 Maven 工程根目录（里面要有 pom.xml）")
			} else {
				add(LevelOk, "本地项目路径可用", "："+proj, "")
			}
		}
	}

	// 分支：选了就说明一下打的是哪个分支的内容 —— 用户最容易搞混的就是
	// 「本地在 B 分支，配置里选的是 A 分支」。
	//
	// 放在 needsBuild 之后：只上传不打包时根本不涉及分支
	//（传的是工作目录里现成的 jar），这时候提分支是误导。
	if !needsBuild {
		// 只上传不打包 —— 本地工程目录有了就够，JDK / Maven 用不上。
		return res
	}

	if branch := strings.TrimSpace(app.Branch); branch != "" && proj != "" {
		cur, err := gitx.CurrentBranch(proj)
		switch {
		case err != nil:
			add(LevelWarn, "读不到分支信息，将直接用当前目录内容打包", "："+err.Error(),
				"确认这个目录是不是 Git 仓库、机器上有没有装 Git；装不了的话可以先把「部署分支」清空")
		case cur == branch:
			add(LevelInfo, "部署分支就是当前分支", "："+branch,
				"就在你的工作目录里打包（含你本地的未提交改动）")
		default:
			add(LevelInfo, "将按另一个分支的已提交内容打包", "："+branch+"（当前分支 "+cur+"）",
				"你的工作目录不受影响 —— 正在改的东西原样保留，导出的是该分支已提交的内容")
		}
	}

	// ── 3. JDK ───────────────────────────────────────────────────────────
	//
	// 顺带认一下 JRE / JDK：只装了 JRE 的话 Maven 编译那一步会报
	// "No compiler is provided in this environment. Perhaps you are running on a JRE
	// rather than a JDK?" —— 同样的意思，但没人看得懂。
	//
	// 这里只给**警告**不拦人：有的工程压根没有源码要编译，JRE 也够用。
	jdk := strings.TrimSpace(s.JDKHome)
	if jdk == "" {
		p, err := exec.LookPath("java")
		switch {
		case err != nil:
			add(LevelErr, "没有可用的 JDK：系统 PATH 里找不到 java", "",
				"在「设置」里填写 JDK 路径（例如 C:\\Java\\jdk-17，要指到 JDK 安装根目录）")
		case lookAny("javac.exe", "javac") == "":
			add(LevelWarn, "系统 PATH 里的 java 看着像 JRE，不是 JDK（找不到 javac）", "："+p,
				"在「设置」里填写 JDK 路径（要能编译，得用带 javac 的完整 JDK）")
		default:
			add(LevelOk, "JDK 可用（取自系统 PATH，「设置」里未指定）", "："+p, "")
		}
	} else if !dirHasFile(jdk, "bin", javaExeName()) {
		add(LevelErr, "「设置」里的 JDK 路径无效", "："+jdk+"（找不到 "+filepath.Join("bin", javaExeName())+"）",
			"在「设置」里把 JDK 路径改成 JDK 安装根目录（里面要有 bin\\java.exe）")
	} else if !dirHasFile(jdk, "bin", javacExeName()) {
		add(LevelWarn, "「设置」里指的是 JRE，不是 JDK（找不到 javac，编译不了）", "："+jdk,
			"把 JDK 路径改成带 javac 的完整 JDK 目录")
	} else {
		add(LevelOk, "JDK 路径可用", "："+jdk, "")
	}

	// ── 4. Maven ─────────────────────────────────────────────────────────
	mvn := strings.TrimSpace(s.MavenHome)
	if mvn == "" {
		if p := lookAny("mvn.cmd", "mvn"); p != "" {
			add(LevelOk, "Maven 可用（取自系统 PATH，「设置」里未指定）", "："+p, "")
		} else {
			add(LevelErr, "没有可用的 Maven：系统 PATH 里找不到 mvn", "",
				"在「设置」里填写 Maven 路径（例如 D:\\maven\\apache-maven-3.9.6）")
		}
	} else if !dirHasFile(mvn, "bin", "mvn.cmd") && !dirHasFile(mvn, "bin", "mvn") {
		add(LevelErr, "「设置」里的 Maven 路径无效", "："+mvn+"（找不到 "+filepath.Join("bin", "mvn.cmd")+"）",
			"在「设置」里把 Maven 路径改成 Maven 安装根目录（里面要有 bin\\mvn.cmd）")
	} else {
		add(LevelOk, "Maven 路径可用", "："+mvn, "")
	}

	// ── 5. 本地仓库 ──────────────────────────────────────────────────────
	repo := strings.TrimSpace(s.MavenRepo)
	if repo == "" {
		add(LevelInfo, "未指定本地仓库路径，Maven 将使用默认的 ~/.m2/repository", "", "")
	} else if st, err := os.Stat(repo); err == nil {
		if !st.IsDir() {
			add(LevelErr, "本地仓库路径是一个文件，不是目录", "："+repo,
				"在「设置」里把本地仓库路径改成一个目录")
		} else {
			add(LevelOk, "本地仓库路径可用", "："+repo, "")
		}
	} else {
		// 目录不存在 —— Maven 会自己建，但**前提是上级目录存在**。
		// 上级都没有的话 Maven 只会报一句 "Could not create local repository at ..."。
		parent := filepath.Dir(repo)
		if st, err := os.Stat(parent); err != nil || !st.IsDir() {
			add(LevelErr, "本地仓库路径的上级目录不存在，Maven 建不出这个目录", "："+repo,
				"先手动建好 "+parent+" 这个目录，或者把本地仓库路径改成一个已存在的目录")
		} else {
			add(LevelWarn, "本地仓库目录不存在，Maven 会自动创建", "："+repo,
				"如果该目录所在的磁盘不可写，请先手动创建它")
		}
	}

	return res
}

// LogPreflight 把预检结果逐条打进部署日志。
//
// 格式固定成「标记 + 标题 + 细节」，下面缩进一行给出「去哪儿改」——
// 用户照着改就行，不用猜。
func LogPreflight(log Logger, pf PreflightResult) {
	if len(pf.Issues) == 0 {
		log(LevelOk, "环境预检通过")
		return
	}
	if pf.Errs == 0 && pf.Warnings == 0 {
		log(LevelOk, fmt.Sprintf("环境预检通过（%d 项检查）", len(pf.Issues)))
	} else {
		log(LevelInfo, fmt.Sprintf("环境预检：%d 项检查（%d 项必须修正 · %d 项需要留意）",
			len(pf.Issues), pf.Errs, pf.Warnings))
	}
	for _, it := range pf.Issues {
		mark := "·"
		switch it.Level {
		case LevelErr:
			mark = "✗"
		case LevelWarn:
			mark = "!"
		case LevelOk:
			mark = "✓"
		}
		line := "  " + mark + " " + it.Title
		if it.Detail != "" {
			line += it.Detail
		}
		log(it.Level, line)
		if it.Fix != "" {
			log(LevelInfo, "      → "+it.Fix)
		}
	}
}

// ─── 小工具 ──────────────────────────────────────────────────────────────────

// javaExeName Java 可执行文件名（Windows 是 .exe）。
func javaExeName() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}

// javacExeName javac 可执行文件名 —— 有它才说明是 JDK 而不是 JRE。
func javacExeName() string {
	if runtime.GOOS == "windows" {
		return "javac.exe"
	}
	return "javac"
}

// dirHasFile 判断 dir/parts... 下的文件是否存在且不是目录。
func dirHasFile(dir string, parts ...string) bool {
	p := filepath.Join(append([]string{dir}, parts...)...)
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// lookAny 按顺序在 PATH 里找，返回第一个找到的可执行文件（找不到返回空串）。
func lookAny(names ...string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	return ""
}
