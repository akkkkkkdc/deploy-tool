// Package gitx 读本机 Git 仓库的分支信息，并能把指定分支的内容导出来。
//
// 用的是 git 命令行（不是 go-git）：目标机器上装了 Git 的人本来就多，
// 而引 go-git 会多出一堆依赖，还不一定支持用户那些老版本 Git。
//
// 这个包**只读**用户的工作目录：列分支、看当前分支都不碰索引；
// 导出分支时用的是 git archive —— 它只读提交对象，不切分支、不 stash、
// 也不碰 .git 里的任何东西，用户正在改的东西原样保留。
package gitx

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Branch 一个可以选的分支。
type Branch struct {
	// Name 分支名。远程分支是 origin/main 这种形式。
	Name string `json:"name"`
	// Current 当前工作目录就在这个分支上。
	Current bool `json:"current"`
	// Remote 是远程分支（本地只缓存了它的引用，没有检出）。
	Remote bool `json:"remote"`
}

// RepoInfo 一个本地目录的 Git 情况。
type RepoInfo struct {
	// IsRepo 这个目录在一个 Git 仓库里。
	IsRepo bool `json:"isRepo"`
	// Root 仓库根目录（不是仓库时为空）。
	Root string `json:"root"`
	// Current 当前分支（不是仓库时为空）。
	Current string `json:"current"`
	// Branches 可选的分支列表。
	Branches []Branch `json:"branches"`
	// Message 不能选分支时的说明，给界面直接显示。
	Message string `json:"message"`
}

// Inspect 看看这个目录能不能选分支。
//
// **不返回 error** —— 「不是仓库」「没装 git」「目录不存在」都不是错误，
// 只是"选不了分支"，这种情况应该退回到老行为（直接用当前目录打包），
// 不能拦着用户部署。所有原因都写进 Message 里。
func Inspect(dir string) RepoInfo {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return notARepo("尚未填写本地项目路径")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return notARepo("本机没有找到 git 命令，无法读取分支（将直接使用当前目录内容）")
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return notARepo("本地项目路径不存在或不是一个目录")
	}
	inside, err := run(git, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(inside) != "true" {
		return notARepo("该目录不是 Git 仓库（将直接使用当前目录内容打包）")
	}

	root, err := run(git, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return notARepo("读不到仓库根目录：" + firstLine(root))
	}
	root = filepath.Clean(filepath.FromSlash(strings.TrimSpace(root)))

	current, _ := CurrentBranch(dir)
	if current == "HEAD" {
		// 游离 HEAD（detached）：HEAD 本身不是分支名。
		// 看看有没有哪个分支正好指在 HEAD 上 —— 有就拿它当"当前分支"，
		// 否则界面上会出现"当前分支 = HEAD"但下拉里根本没有这一项的情况。
		if b := branchAtHead(git, dir); b != "" {
			current = b
		}
	}

	branches := []Branch{}
	for _, name := range refNames(git, dir, "refs/heads/") {
		branches = append(branches, Branch{Name: name, Current: name == current})
	}
	for _, name := range refNames(git, dir, "refs/remotes/") {
		// origin/HEAD 是符号引用，指向默认分支，别当成一个真分支。
		if strings.HasSuffix(name, "/HEAD") {
			continue
		}
		branches = append(branches, Branch{Name: name, Current: name == current, Remote: true})
	}
	// 排序：当前分支排最前，然后**本地分支**按名字排，远程分支排在本地之后。
	//
	// 为什么要把远程的挪到最后：分支一多（用户的仓库几十个分支），
	// `origin/xxx` 混在本地分支中间会把列表弄得很难扫 ——
	// 本地分支才是平时要选的那些。
	sort.SliceStable(branches, func(i, j int) bool {
		if branches[i].Current != branches[j].Current {
			return branches[i].Current
		}
		if branches[i].Remote != branches[j].Remote {
			return !branches[i].Remote
		}
		return branches[i].Name < branches[j].Name
	})

	return RepoInfo{
		IsRepo:   true,
		Root:     root,
		Current:  current,
		Branches: branches,
	}
}

// notARepo 造一个「选不了分支」的结果。
//
// Branches 必须是**空切片而不是 nil** —— nil 切片序列化成 JSON 是 null，
// 前端拿到 null 再 .map() 就直接抛异常，整个界面会白掉。
func notARepo(msg string) RepoInfo {
	return RepoInfo{IsRepo: false, Branches: []Branch{}, Message: msg}
}

// branchAtHead 找一下哪个本地分支正好指在 HEAD 上（游离 HEAD 时用）。
//
// 用 for-each-ref 而不是 `git branch --points-at HEAD` —— 后者在游离状态下
// 会多打一行伪分支 "(HEAD detached at refs/heads/main)"，第一行正好是它。
//
// 找不到就返回空串 —— 真的游离在某个没有分支的提交上，那就只能让用户自己选。
func branchAtHead(git, dir string) string {
	out, err := run(git, dir, "for-each-ref", "--points-at", "HEAD",
		"--format=%(refname:short)", "refs/heads/")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

// CurrentBranch 读这个目录当前在哪个分支上。
//
// 游离状态（detached HEAD）时返回 "HEAD"；仓库还没有任何提交时返回分支名。
func CurrentBranch(dir string) (string, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("本机没有找到 git 命令")
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", fmt.Errorf("目录为空")
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", fmt.Errorf("目录不存在：%s", dir)
	}
	// 先确认这是个 Git 仓库的工作树 —— 非仓库目录要报错，
	// 不能一路走到 symbolic-ref 失败就当成「游离 HEAD」。
	inside, err := run(git, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(inside) != "true" {
		return "", fmt.Errorf("该目录不是 Git 仓库：%s", dir)
	}
	// symbolic-ref 读的是 HEAD 指向哪个分支；游离状态下（detached）它会失败。
	//
	// 失败就说明是游离 HEAD —— 返回 "HEAD" 这个固定值。
	// **不能**用 `git rev-parse --abbrev-ref HEAD` 的输出：那在新版 git 上
	// 返回的是 "(HEAD detached at refs/heads/main)" 这种带说明的字符串。
	if out, err := run(git, dir, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		if name := strings.TrimSpace(out); name != "" {
			return name, nil
		}
	}
	return "HEAD", nil
}

// RepoRoot 读目录所在仓库的根目录。
//
// 不是仓库（或者没装 git）时返回空串 —— 不是错误，
// 调用方退回「就按这个目录处理」。
func RepoRoot(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	out, err := run(git, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	root := filepath.Clean(filepath.FromSlash(strings.TrimSpace(out)))
	if root == "" {
		return ""
	}
	return root
}

// RepoPrefix 读目录相对于仓库根的位置（形如 "svc/app"，仓库根本身返回空串）。
//
// 用 git 自己算（rev-parse --show-prefix），不要自己算相对路径：
// git 报的是长路径，用户给的可能是 8.3 短路径
// （C:\Users\demo-u~1\... vs C:\Users\demo-user\...），两者字符串不同，
// 硬算会得到一串 ".."，拼回去正好落回仓库自己。
//
// 失败（没装 git、git 报错）时返回错误 —— 调用方要能区分
// 「项目就在仓库根」（返回空串，不是错误）和「算不出来」（错误）。
func RepoPrefix(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", fmt.Errorf("目录为空")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("找不到 git：%w", err)
	}
	out, err := run(git, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return "", fmt.Errorf("git rev-parse --show-prefix 失败：%w", err)
	}
	return strings.Trim(strings.TrimSpace(out), "/"), nil
}

// CommitOf 读某个分支当前指向的提交号（短的，8 位）。
//
// 用途：把"这次打的包对应哪个提交"写进部署日志。
// 分支会往前走，同样的分支名隔一天打出来的包就不是同一个东西了 ——
// 光记分支名不够，得记提交号。
//
// 读不到就返回空串（不是错误）：只是日志里少一行，不该拦着用户部署。
func CommitOf(dir, branch string) string {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return ""
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	out, err := run(git, dir, "rev-parse", "--short=8", "--verify", "--quiet", branch+"^{commit}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ExportBranch 把某个分支的**已提交内容**导出到临时目录，返回可直接构建的目录。
//
// 做法是 git archive（只读提交对象，输出一个 zip）再解到临时目录。
// 整个过程：
//   - 不切分支、不 stash、不 checkout —— 用户的工作目录和 .git 都没被动过；
//   - 导出的是**已提交**的内容，不含未提交改动，也不含未纳入版本管理的文件；
//   - 不含子模块的内容（Java 工程很少用到）。
//
// 返回的 cleanup 负责删掉临时目录，调用方必须 defer 它。
// 它返回删除失败的错误 —— 部署中途取消时 maven 的 java 子进程可能还占着
// 那些文件，删不掉就该告诉用户，别让临时目录越积越多。
func ExportBranch(dir, branch string) (string, func() error, error) {
	noop := func() error { return nil }
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return "", noop, fmt.Errorf("分支名为空")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return "", noop, fmt.Errorf("本机没有找到 git 命令，无法按分支打包")
	}
	dir = strings.TrimSpace(dir)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", noop, fmt.Errorf("本地项目路径不存在：%s", dir)
	}
	if _, err := run(git, dir, "rev-parse", "--is-inside-work-tree"); err != nil {
		return "", noop, fmt.Errorf("本地项目路径不在 Git 仓库里：%s", dir)
	}

	// 分支得真的存在（有提交）—— 否则 git archive 会导出一个空目录，
	// 后面 Maven 在空目录里报错，用户根本看不懂。
	if _, err := run(git, dir, "rev-parse", "--verify", "--quiet", branch+"^{commit}"); err != nil {
		return "", noop, fmt.Errorf("分支 %s 不存在，或它一个提交都没有", branch)
	}

	// 仓库根目录 —— git archive 必须**在根目录跑**。
	//
	// git archive 会按当前工作目录裁剪导出内容：在 svc/ 里跑就只导出 svc/ 那一段
	// （而且不带目录前缀），整棵树就丢了。所以这里先拿到根目录，导出整棵树，
	// 再按工程在仓库里的相对位置定位。
	root, err := run(git, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", noop, fmt.Errorf("读不到仓库根目录：%s", dir)
	}
	root = filepath.Clean(filepath.FromSlash(strings.TrimSpace(root)))

	// 目录名里带上进程号 —— 异常退出留下的目录能被清扫掉。
	base, err := os.MkdirTemp("", fmt.Sprintf("dtb-%d-", os.Getpid()))
	if err != nil {
		return "", noop, fmt.Errorf("创建临时目录失败：%w", err)
	}
	cleanup := func() error { return os.RemoveAll(base) }

	zipPath := filepath.Join(base, "src.zip")
	if out, err := run(git, root, "archive", "--format=zip", "-o", zipPath, branch); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("导出分支 %s 失败：%s", branch, firstLine(out))
	}
	tree := filepath.Join(base, "tree")
	if err := extractZip(zipPath, tree); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("解压分支 %s 失败：%w", branch, err)
	}
	// zip 用完就删 —— 解压出来的内容才是要用的。
	// 不删的话峰值占用是「zip + 解压后的内容」两份，
	// 300MB 的项目凭空多占几百兆。
	_ = os.Remove(zipPath)

	// 工程可能只是仓库里的一个子目录 —— 相对位置**让 git 自己报**
	// （git rev-parse --show-prefix）。
	//
	// 别用 filepath.Rel 自己算：git 报的是长路径，用户给的可能是 8.3 短路径
	// （C:\Users\demo-u~1\... vs C:\Users\demo-user\...），两者字符串不同，
	// Rel 会算出一串 ".."，拼回去正好落回仓库自己 —— 导出的就成了当前分支。
	prefix, err := run(git, dir, "rev-parse", "--show-prefix")
	if err != nil {
		cleanup()
		return "", noop, fmt.Errorf("读工程在仓库里的相对位置失败：%s", firstLine(prefix))
	}
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")

	buildDir := tree
	if prefix != "" {
		buildDir = filepath.Join(tree, filepath.FromSlash(prefix))
	}
	// 保险：算出来的目录必须还在导出目录里，不能因为路径换算跑出去。
	if rel, err := filepath.Rel(tree, buildDir); err != nil || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		cleanup()
		return "", noop, fmt.Errorf("分支 %s 里的工程目录定位失败", branch)
	}
	if st, err := os.Stat(buildDir); err != nil || !st.IsDir() {
		cleanup()
		return "", noop, fmt.Errorf("分支 %s 里没有工程目录 %s", branch, prefix)
	}
	return buildDir, cleanup, nil
}

// ─── 内部工具 ─────────────────────────────────────────────────────────────────

// run 跑一条 git 命令，返回去掉首尾空白的输出。
func run(git, dir string, args ...string) (string, error) {
	cmd := exec.Command(git, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	hideWindow(cmd)
	// GIT_OPTIONAL_LOCKS=0：不让 git 去抢索引锁 —— 界面在用户干活时读一下
	// 分支，不该把用户正在跑的 git 命令卡住。
	cmd.Env = append(os.Environ(),
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	)
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, err
	}
	return s, nil
}

// refNames 列出某个引用前缀下的所有引用名。
func refNames(git, dir, prefix string) []string {
	out, err := run(git, dir, "for-each-ref", "--format=%(refname:short)", prefix)
	if err != nil {
		return nil
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			names = append(names, line)
		}
	}
	return names
}

// extractZip 把 zip 解到 dest。
func extractZip(zipPath, dest string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	root := filepath.Clean(dest)
	for _, f := range r.File {
		name := filepath.FromSlash(f.Name)
		if name == "" {
			continue
		}
		// 防目录穿越（zip 里带 ../ 的条目直接丢掉）。
		if filepath.IsAbs(name) || strings.Contains(name, ".."+string(os.PathSeparator)) ||
			strings.HasPrefix(name, "..") {
			continue
		}
		target := filepath.Join(root, name)
		if !strings.HasPrefix(target, root+string(os.PathSeparator)) {
			continue
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := writeZipFile(f, target); err != nil {
			return err
		}
	}
	return nil
}

// writeZipFile 把一个 zip 条目写成磁盘文件。
func writeZipFile(f *zip.File, target string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, f.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, rc); err != nil {
		return err
	}
	return out.Close()
}

// firstLine 取输出里的第一行（git 的报错通常第一行就是关键信息）。
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "未知错误"
	}
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}
