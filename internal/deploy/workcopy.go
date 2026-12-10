package deploy

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"deploytool/internal/gitx"
)

// 工作目录副本。
//
// 为什么需要它：**就地打包**会在用户自己的工作目录里跑 mvn package ——
// 默认还带 clean，会把 target/ 整个删掉。用户开着 IDEA 的时候，
// 这就是在跟 IDE 抢同一个目录：IDE 刚编出来的 class 被删掉，
// 两边同时写 target/classes，打出来的包可能是半成品。
//
// 所以现在**一律在临时副本里编译**：
//   - 选了别的分支 → 复制该分支的已提交内容（git archive，见 gitx.ExportBranch）；
//   - 没选分支 / 选的就是当前分支 / 不是 Git 仓库 → 复制当前工作目录。
//
// 两种情况下**产物内容跟以前一样**，只是不再碰用户的工作目录。
//
// 复制工作目录而不是用 git archive，是为了让"你本地还没提交的改动"照样进包 ——
// 就地打包时 Maven 看得到的就是整个工作目录，语义不能变。

// workCopySkipDirs 复制时不带过去的目录名。
//
// .git 不在这里 —— 它由 skipGit 参数单独控制（有的工程要用，见 gitMetaPlugins）。
// target —— 编译产物；带过去只会浪费空间，还可能把 IDE 的半成品带进副本
// .idea/.gradle —— IDE / 构建工具的私有目录
var workCopySkipDirs = map[string]bool{
	"target":       true,
	".idea":        true,
	".gradle":      true,
	".svn":         true,
	".hg":          true,
	"node_modules": true,
}

// gitMetaPlugins 这些插件要读 .git 里的信息才能工作。
//
// 副本里默认不带 .git（它可能几百 MB），但工程里用了这些插件时
// Maven 会因为拿不到 git 信息而构建失败 —— 那种时候就把 .git 也复制过去。
var gitMetaPlugins = []string{
	"git-commit-id",
	"buildnumber-maven-plugin",
	"buildnumber",
}

// needsGitDir 看这个目录树里有没有用到需要 git 信息的插件。
func needsGitDir(root string) bool {
	found := false
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return nil
		}
		if d.IsDir() {
			// .git 里不会有 pom.xml，不用进去看。
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			if workCopySkipDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(d.Name(), "pom.xml") {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		low := strings.ToLower(string(b))
		for _, p := range gitMetaPlugins {
			if strings.Contains(low, p) {
				found = true
				return nil
			}
		}
		return nil
	})
	return found
}

// CopyWorkTree 把项目目录复制到临时目录，返回副本里的**项目目录**与清理函数。
//
// 复制源尽量取仓库根目录 —— 多模块工程的父 pom 在项目目录外面
// （`../pom.xml`），只复制项目目录会让 maven 找不到它、构建直接失败。
// 取到仓库根时，副本里项目的相对位置跟原来一模一样。
//
// 清理函数返回删除失败的错误 —— Maven 的 java 子进程可能还占着那些文件，
// 删不掉就该告诉用户，别让临时目录越积越多。
//
// logf 可选：给了就把过程中的提醒（复制源退化了之类）说给用户听。
func CopyWorkTree(projectPath string, logf ...func(level, format string, a ...any)) (string, func() error, error) {
	noop := func() error { return nil }
	log := func(level, format string, a ...any) {}
	if len(logf) > 0 && logf[0] != nil {
		log = logf[0]
	}
	src := strings.TrimSpace(projectPath)
	if src == "" {
		return "", noop, fmt.Errorf("没有填本地项目路径")
	}
	st, err := os.Stat(src)
	if err != nil || !st.IsDir() {
		return "", noop, fmt.Errorf("本地项目路径不存在或不是一个目录：%s", src)
	}

	// 复制源：项目在仓库里就复制整个仓库，项目在仓库外就只复制它自己。
	//
	// 项目在仓库里的相对位置**让 git 自己报**（rev-parse --show-prefix）——
	// 用户给的路径可能是 8.3 短路径，自己算相对路径会算错。
	copySrc := src
	prefix := ""
	if root := gitx.RepoRoot(src); root != "" {
		p, perr := gitx.RepoPrefix(src)
		switch {
		case perr != nil:
			// git 自己报错了 —— 说一声，别静悄悄地只复制项目目录：
			// 多模块工程的父 pom 在外面，缺了它 Maven 的报错很难看懂。
			log("warn", "算不出项目在仓库里的相对位置（%v），只复制项目目录本身；"+
				"如果是多模块工程，父 pom 可能不在副本里", perr)
		case p == "":
			// 项目就是仓库根 —— 这是正常情况，不是错误。
		default:
			copySrc = root
			prefix = p
		}
	}

	// 目录名里带上进程号 —— 异常退出留下的目录能被清扫掉
	// （见 tmpsweep.go：进程没了就删，还活着的跳过）。
	base, err := os.MkdirTemp("", fmt.Sprintf("%s%d-", tempPrefixWorkCopy, os.Getpid()))
	if err != nil {
		return "", noop, fmt.Errorf("创建临时目录失败：%w", err)
	}
	cleanup := func() error { return os.RemoveAll(base) }
	tree := filepath.Join(base, "tree")
	// 用了需要 git 信息的插件时，.git 也要复制过去。
	keepGit := needsGitDir(copySrc)
	if err := copyTree(copySrc, tree, !keepGit); err != nil {
		_ = cleanup()
		return "", noop, fmt.Errorf("复制工作目录失败：%w", err)
	}

	// 副本里的项目目录：跟原来相对于复制源的相对位置一致。
	dst := tree
	if prefix != "" {
		dst = filepath.Join(tree, filepath.FromSlash(prefix))
		if st, err := os.Stat(dst); err != nil || !st.IsDir() {
			_ = cleanup()
			return "", noop, fmt.Errorf("副本里找不到项目目录：%s", dst)
		}
	}
	return dst, cleanup, nil
}

// copyTree 递归复制目录。
//
// skipGit 为 true 时跳过 .git 目录。
func copyTree(src, dst string, skipGit bool) error {
	c := &copier{skipGit: skipGit, visited: map[string]bool{}}
	// 复制源本身也记进 visited：目录软链指回祖先时别再钻进去。
	if real, err := filepath.EvalSymlinks(src); err == nil {
		c.visited[real] = true
	}
	return c.tree(src, dst)
}

// copier 复制工作目录时的上下文。
type copier struct {
	// skipGit 为 true 时跳过 .git 目录。
	skipGit bool
	// visited 已经钻进去过的软链目标（真实路径）—— 防止目录软链互相指回来时死循环。
	visited map[string]bool
}

// tree 递归复制一棵目录树。
func (c *copier) tree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if c.skipGit && name == ".git" {
				return fs.SkipDir
			}
			if workCopySkipDirs[name] {
				return fs.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if c.skipGit && name == ".git" {
			return nil
		}
		if workCopySkipDirs[name] {
			return nil
		}
		return c.entry(path, filepath.Join(dst, rel), d)
	})
}

// entry 复制一个文件或软链。
func (c *copier) entry(src, dst string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return c.symlink(src, dst)
	}
	if !info.Mode().IsRegular() {
		// 设备文件、socket 之类的复制不了也没意义 —— 跳过。
		return nil
	}
	return copyPlainFile(src, dst, info.Mode().Perm())
}

// symlink 处理符号链接。
//
// Windows 上创建链接要管理员权限，很多机器没这个权限 —— 所以不建链接，
// 把链接指向的内容拷过去，编译结果一样。
//
// **指向目录的链接要把整个目录复制过去。**
// 以前这里直接把目录链接跳过了 —— 副本里那份目录凭空消失，
// Maven 照样打出包、照样部署，只是少了一堆配置和模板，问题极难查。
func (c *copier) symlink(src, dst string) error {
	target, err := os.Readlink(src)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(src), target)
	}
	st, err := os.Stat(target)
	if err != nil {
		// 链接指向的东西没了 —— 跳过，别让整个复制失败。
		return nil
	}
	if st.IsDir() {
		real, rerr := filepath.EvalSymlinks(target)
		if rerr != nil {
			real = target
		}
		if c.visited[real] {
			// 指回自己或指回祖先 —— 别再往下钻了。
			return nil
		}
		c.visited[real] = true
		return c.tree(target, dst)
	}
	if !st.Mode().IsRegular() {
		return nil
	}
	return copyPlainFile(target, dst, st.Mode().Perm())
}

// copyPlainFile 复制一个普通文件，保留权限位（mvnw 这类脚本要可执行）。
//
// 不可执行的文件一律补上属主可写位：源文件是只读（0444）时，
// 副本也会是只读，Maven 往里面写东西时会失败。
func copyPlainFile(src, dst string, mode fs.FileMode) error {
	perm := mode.Perm()
	if perm&0o111 == 0 {
		perm |= 0o200
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
