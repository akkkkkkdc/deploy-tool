package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newBranchRepo 建一个两分支的仓库：main 上是 version=1，feature 上是 version=2，
// 当前检出 main。
func newBranchRepo(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("本机没有 git，跳过分支核对用例")
	}
	dir := t.TempDir()

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(git, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+filepath.Join(dir, "no-global-config"),
			"GIT_CONFIG_SYSTEM="+filepath.Join(dir, "no-system-config"),
			"GIT_AUTHOR_NAME=dt", "GIT_AUTHOR_EMAIL=dt@example.com",
			"GIT_COMMITTER_NAME=dt", "GIT_COMMITTER_EMAIL=dt@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败：%v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	run("-c", "init.defaultBranch=main", "init")
	write("version.txt", "1")
	run("add", "-A")
	run("commit", "-m", "init")
	run("checkout", "-b", "feature")
	write("version.txt", "2")
	run("add", "-A")
	run("commit", "-m", "feature")
	run("checkout", "main")
	return dir
}

// TestBranchCheckDiffers 分支不一致时要弹二次确认。
func TestBranchCheckDiffers(t *testing.T) {
	dir := newBranchRepo(t)
	ch := branchCheckFor(dir, "feature")
	if !ch.Differs {
		t.Fatalf("选了 feature、本地在 main，应当判定为不一致：%+v", ch)
	}
	if ch.Selected != "feature" || ch.Current != "main" {
		t.Fatalf("分支名不对：%+v", ch)
	}
	// 提示里两个分支名都要出现，用户才看得出是哪个对哪个
	for _, want := range []string{"feature", "main"} {
		if !strings.Contains(ch.Message, want) {
			t.Fatalf("提示里应当出现分支名 %q：%q", want, ch.Message)
		}
	}
	if !strings.Contains(ch.Message, "确定要部署吗") {
		t.Fatalf("提示里应当问一句「确定要部署吗」：%q", ch.Message)
	}
}

// TestBranchCheckSame 分支一致时不弹窗。
func TestBranchCheckSame(t *testing.T) {
	dir := newBranchRepo(t)
	ch := branchCheckFor(dir, "main")
	if ch.Differs {
		t.Fatalf("分支一致时不该弹确认：%+v", ch)
	}
	if ch.Current != "main" {
		t.Fatalf("当前分支应当是 main：%+v", ch)
	}
}

// TestBranchCheckNoBranch 没配分支时不核对、不弹窗。
//
// 但**本地当前分支照样要读出来** ——
// 界面上的「部署分支」徽标就是靠它显示"现在实际在哪个分支上"，
// 没配分支的时候更需要知道（用户 12-08 10:10 反馈：点了没反应）。
func TestBranchCheckNoBranch(t *testing.T) {
	dir := newBranchRepo(t)
	ch := branchCheckFor(dir, "")
	if ch.Differs {
		t.Fatalf("没配分支时不该弹确认：%+v", ch)
	}
	if ch.Selected != "" {
		t.Fatalf("Selected 应当是空串：%+v", ch)
	}
	if ch.Current != "main" {
		t.Fatalf("没配分支时也应当读出本地当前分支（main）：%+v", ch)
	}
	if !strings.Contains(ch.Message, "main") {
		t.Fatalf("提示里应当写明当前分支名：%q", ch.Message)
	}
}

// TestBranchCheckNoBranchNotARepo 没配分支、目录又不是仓库 ——
// 不该报错，但得说清楚读不到分支。
func TestBranchCheckNoBranchNotARepo(t *testing.T) {
	dir := t.TempDir()
	ch := branchCheckFor(dir, "")
	if ch.Differs {
		t.Fatalf("没配分支时不该弹确认：%+v", ch)
	}
	if ch.Current != "" {
		t.Fatalf("不是仓库时 Current 应当是空串：%+v", ch)
	}
	if ch.Message == "" {
		t.Fatal("应当说清楚为什么读不到分支")
	}
}

// TestBranchCheckEmptyPath 项目路径没填 —— 不能去进程 CWD 里找分支。
//
// gitx.CurrentBranch 对空目录直接报错，就是为了这个：
// 空路径时 git 会在当前工作目录跑，报出来的是**工具自己的目录**，
// 那不是用户的仓库，分支名是错的。
func TestBranchCheckEmptyPath(t *testing.T) {
	ch := branchCheckFor("", "")
	if ch.Differs {
		t.Fatalf("空路径时不该弹确认：%+v", ch)
	}
	if ch.Current != "" {
		t.Fatalf("空路径时 Current 应当是空串（不能读进程 CWD 的分支）：%+v", ch)
	}
	if ch.Message == "" {
		t.Fatal("应当说清楚为什么读不到分支")
	}
}

// TestBranchCheckNotARepo 不是 git 仓库 —— 不拦人，照常部署。
func TestBranchCheckNotARepo(t *testing.T) {
	dir := t.TempDir()
	ch := branchCheckFor(dir, "feature")
	if ch.Differs {
		t.Fatalf("不是仓库时不该弹确认：%+v", ch)
	}
	if ch.Message == "" {
		t.Fatal("应当说清楚为什么读不到分支")
	}
}
