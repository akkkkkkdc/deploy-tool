package gitx

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitBin 找到 git 命令；找不到就跳过这些用例。
func gitBin(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		t.Skip("本机没有 git，跳过 gitx 用例")
	}
	return p
}

// newRepo 建一个有两个分支的仓库：
//
//	main    分支上是 version=1
//	feature 分支上是 version=2
//
// 当前检出的是 feature（模拟"用户正在 feature 分支上改东西"）。
func newRepo(t *testing.T) (string, string) {
	t.Helper()
	git := gitBin(t)
	dir := t.TempDir()

	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(git, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+filepath.Join(dir, "no-such-global-config"),
			"GIT_CONFIG_SYSTEM="+filepath.Join(dir, "no-such-system-config"),
			"GIT_AUTHOR_NAME=dt", "GIT_AUTHOR_EMAIL=dt@example.com",
			"GIT_COMMITTER_NAME=dt", "GIT_COMMITTER_EMAIL=dt@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v 失败：%v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	runGit("-c", "init.defaultBranch=main", "init")
	writeFile(t, filepath.Join(dir, "version.txt"), "1\n")
	writeFile(t, filepath.Join(dir, "pom.xml"), "<project/>\n")
	runGit("add", "-A")
	runGit("commit", "-m", "init")

	runGit("checkout", "-b", "feature")
	writeFile(t, filepath.Join(dir, "version.txt"), "2\n")
	runGit("add", "-A")
	runGit("commit", "-m", "feature change")

	// 回到 main，但工作目录里留着未提交的改动 —— 模拟用户正在改东西。
	runGit("checkout", "main")
	writeFile(t, filepath.Join(dir, "dirty.txt"), "wip\n")

	return dir, git
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestCommitOf 读分支当前指向的提交号。
//
// 用途：部署日志里要写清"这次打的包对应哪个提交" ——
// 光记分支名不够，分支会往前走。
func TestCommitOf(t *testing.T) {
	dir, _ := newRepo(t)
	sha := CommitOf(dir, "main")
	if sha == "" {
		t.Fatal("应当读出 main 分支的提交号")
	}
	if len(sha) != 8 {
		t.Fatalf("提交号应当是 8 位短哈希，实际 %q", sha)
	}
	// 两个分支的提交号不一样 —— 记提交号才分得清打的到底是哪份代码。
	if CommitOf(dir, "feature") == sha {
		t.Fatal("不同分支的提交号不应相同")
	}
	// 读不到的时候返回空串，不能报错。
	if got := CommitOf(dir, "no-such-branch"); got != "" {
		t.Fatalf("分支不存在时应当返回空串，实际 %q", got)
	}
	if got := CommitOf(dir, ""); got != "" {
		t.Fatalf("分支名为空时应当返回空串，实际 %q", got)
	}
}

func TestInspectListsBranches(t *testing.T) {
	dir, _ := newRepo(t)
	info := Inspect(dir)
	if !info.IsRepo {
		t.Fatalf("应当认出这是仓库，实际 %+v", info)
	}
	if info.Current != "main" {
		t.Fatalf("当前分支应当是 main，实际 %q", info.Current)
	}
	names := map[string]bool{}
	for _, b := range info.Branches {
		names[b.Name] = true
		if b.Name == "main" && !b.Current {
			t.Fatalf("main 应当标记为当前分支：%+v", b)
		}
	}
	if !names["main"] || !names["feature"] {
		t.Fatalf("分支列表应当同时有 main 和 feature，实际 %v", names)
	}
	// 当前分支排最前
	if len(info.Branches) > 0 && info.Branches[0].Name != "main" {
		t.Fatalf("当前分支应当排在最前，实际 %+v", info.Branches)
	}
}

// TestInspectSortsLocalBeforeRemote 本地分支要排在远程分支前面。
//
// 用户的仓库有几十个分支，`origin/xxx` 混在本地分支中间很难扫 ——
// 本地分支才是平时要选的那些。
func TestInspectSortsLocalBeforeRemote(t *testing.T) {
	dir, git := newRepo(t)
	// 造一个远程引用：origin/aaa 排在本地 main 前面（按名字）。
	cmd := exec.Command(git, "update-ref", "refs/remotes/origin/aaa", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("造远程引用失败：%v\n%s", err, out)
	}

	info := Inspect(dir)
	if !info.IsRepo {
		t.Fatalf("应当认出这是仓库：%+v", info)
	}
	seenRemote := false
	for _, b := range info.Branches {
		if b.Remote {
			seenRemote = true
			continue
		}
		if seenRemote {
			t.Fatalf("本地分支 %q 排到了远程分支后面：%+v", b.Name, info.Branches)
		}
	}
	// 当前分支仍然排最前。
	if len(info.Branches) > 0 && info.Branches[0].Name != "main" {
		t.Fatalf("当前分支应当排在最前，实际 %+v", info.Branches)
	}
}

func TestInspectNonRepo(t *testing.T) {
	dir := t.TempDir()
	info := Inspect(dir)
	if info.IsRepo {
		t.Fatalf("普通目录不该被当成仓库：%+v", info)
	}
	if info.Message == "" {
		t.Fatal("不是仓库时应当给出说明")
	}
}

// TestInspectBranchListIsNeverNull 分支列表必须是空数组而不是 null。
//
// nil 切片序列化成 JSON 是 null，前端拿到 null 再 .map() 直接抛异常 ——
// 界面会整个白掉（没有 ErrorBoundary，React 会把整棵树卸载）。
func TestInspectBranchListIsNeverNull(t *testing.T) {
	dir := t.TempDir()
	for _, info := range []RepoInfo{Inspect(dir), Inspect("")} {
		if info.Branches == nil {
			t.Fatalf("分支列表不能是 nil：%+v", info)
		}
		b, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"branches":null`) {
			t.Fatalf("序列化出来不能是 null：%s", b)
		}
	}
}

func TestInspectEmptyPath(t *testing.T) {
	info := Inspect("   ")
	if info.IsRepo {
		t.Fatal("空路径不该是仓库")
	}
	if info.Message == "" {
		t.Fatal("空路径应当给出说明")
	}
}

func TestExportBranchKeepsWorktreeUntouched(t *testing.T) {
	dir, _ := newRepo(t)
	before, err := os.ReadFile(filepath.Join(dir, "version.txt"))
	if err != nil {
		t.Fatal(err)
	}

	buildDir, cleanup, err := ExportBranch(dir, "feature")
	if err != nil {
		t.Fatalf("导出分支失败：%v", err)
	}
	defer cleanup()

	got, err := os.ReadFile(filepath.Join(buildDir, "version.txt"))
	if err != nil {
		t.Fatalf("导出目录里没有 version.txt：%v", err)
	}
	// git archive 会按 core.autocrlf 做行尾转换，Windows 上多半是 CRLF，
	// 所以只比内容不比行尾。
	if strings.TrimSpace(string(got)) != "2" {
		t.Fatalf("导出内容应当是 feature 的 version=2，实际 %q", got)
	}

	// 用户的工作目录必须原样不动。
	after, err := os.ReadFile(filepath.Join(dir, "version.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("工作目录被改了：%q -> %q", before, after)
	}
	if _, err := os.Stat(filepath.Join(dir, "dirty.txt")); err != nil {
		t.Fatalf("用户的未提交文件不该被动：%v", err)
	}
	cur, err := CurrentBranch(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cur != "main" {
		t.Fatalf("当前分支不该变，实际 %q", cur)
	}
}

func TestExportBranchSubdirectoryProject(t *testing.T) {
	dir, _ := newRepo(t)
	git := gitBin(t)

	// 建一个子模块目录并在 feature 上提交。
	sub := filepath.Join(dir, "svc")
	writeFile(t, filepath.Join(sub, "pom.xml"), "<project/>\n")
	cmd := exec.Command(git, "add", "-A")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add 失败：%v\n%s", err, out)
	}
	cmd = exec.Command(git, "commit", "-m", "add svc")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=dt", "GIT_AUTHOR_EMAIL=dt@example.com",
		"GIT_COMMITTER_NAME=dt", "GIT_COMMITTER_EMAIL=dt@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit 失败：%v\n%s", err, out)
	}

	buildDir, cleanup, err := ExportBranch(sub, "main")
	if err != nil {
		t.Fatalf("导出子目录失败：%v", err)
	}
	defer cleanup()

	// 导出的目录应当正好是工程目录（相对位置对回去了）。
	if _, err := os.Stat(filepath.Join(buildDir, "pom.xml")); err != nil {
		t.Fatalf("导出目录里应当直接有 pom.xml，实际 %v", err)
	}
}

func TestExportBranchMissingBranch(t *testing.T) {
	dir, _ := newRepo(t)
	_, cleanup, err := ExportBranch(dir, "no-such-branch")
	if cleanup != nil {
		cleanup()
	}
	if err == nil {
		t.Fatal("不存在的分支应当报错")
	}
	if !strings.Contains(err.Error(), "no-such-branch") {
		t.Fatalf("报错里应当带上分支名：%v", err)
	}
}

func TestCurrentBranch(t *testing.T) {
	dir, _ := newRepo(t)
	cur, err := CurrentBranch(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cur != "main" {
		t.Fatalf("当前分支应当是 main，实际 %q", cur)
	}
	if _, err := CurrentBranch(t.TempDir()); err == nil {
		t.Fatal("非仓库目录应当报错")
	}
}

// TestInspectDetachedHead 游离 HEAD（detached）时也要给得出一个能选的东西。
//
// 游离状态下 `git rev-parse --abbrev-ref HEAD` 返回 "HEAD"，而 "HEAD" 不是
// 任何一个分支名 —— 界面上会出现「当前分支 = HEAD」但下拉里没这一项的情况。
func TestInspectDetachedHead(t *testing.T) {
	dir, git := newRepo(t)
	// 游离到 main 的那个提交上
	cmd := exec.Command(git, "checkout", "--detach", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("detach 失败：%v\n%s", err, out)
	}

	info := Inspect(dir)
	if !info.IsRepo {
		t.Fatalf("应当认出这是仓库：%+v", info)
	}
	names := map[string]bool{}
	for _, b := range info.Branches {
		names[b.Name] = true
	}
	if !names[info.Current] {
		t.Fatalf("当前分支 %q 必须在分支列表里（列表：%v）", info.Current, names)
	}
}
