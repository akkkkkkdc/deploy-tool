package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"deploytool/internal/store"
)

// newBranchRepo 建一个仓库：main 分支是 version=1，feature 分支是 version=2，
// 当前检出 main，工作目录里还留着一个未提交的文件。
func newBranchRepo(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("本机没有 git，跳过跨分支打包用例")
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
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	run("-c", "init.defaultBranch=main", "init")
	write("version.txt", "1")
	write("pom.xml", "<project/>")
	run("add", "-A")
	run("commit", "-m", "init")

	run("checkout", "-b", "feature")
	write("version.txt", "2")
	run("add", "-A")
	run("commit", "-m", "feature change")

	run("checkout", "main")
	write("wip.txt", "未提交的改动")
	return dir
}

// TestResolveBuildDirSameBranch 选的就是当前分支 —— 就地打包，什么都不该变。
func TestResolveBuildDirSameBranch(t *testing.T) {
	dir := newBranchRepo(t)
	var logs []string
	logf := func(level, format string, a ...any) {
		logs = append(logs, level+": "+format)
	}

	got, cleanup, err := resolveBuildDir(store.App{Branch: "main"}, dir, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()
	if got != dir {
		t.Fatalf("同分支应当就地打包，实际 %q", got)
	}
}

// TestResolveBuildDirOtherBranch 选了别的分支 —— 打包目录应当是导出来的分支副本，
// 而且**不是**用户的工作目录。
func TestResolveBuildDirOtherBranch(t *testing.T) {
	dir := newBranchRepo(t)
	var logs []string
	logf := func(level, format string, a ...any) {
		logs = append(logs, level+": "+format)
	}

	got, cleanup, err := resolveBuildDir(store.App{Branch: "feature"}, dir, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()

	if got == dir {
		t.Fatal("跨分支打包不该在用户的工作目录里跑")
	}
	// 导出来的内容是 feature 的（version=2）
	b, err := os.ReadFile(filepath.Join(got, "version.txt"))
	if err != nil {
		t.Fatalf("导出的目录里没有 version.txt：%v", err)
	}
	if strings.TrimSpace(string(b)) != "2" {
		t.Fatalf("导出内容应当是 feature 的 version=2，实际 %q", b)
	}
	// 用户的工作目录原样不动
	if _, err := os.Stat(filepath.Join(dir, "wip.txt")); err != nil {
		t.Fatalf("用户的未提交文件不该被动：%v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "version.txt")); strings.TrimSpace(string(b)) != "1" {
		t.Fatalf("工作目录的 version.txt 不该变，实际 %q", b)
	}
}

// TestFindJarInExportedBranch 打完包之后要从**导出目录**里找 jar，
// 不是从用户的工作目录 —— 这一条是跨分支打包能用的关键。
func TestFindJarInExportedBranch(t *testing.T) {
	dir := newBranchRepo(t)
	logf := func(level, format string, a ...any) {}

	buildDir, cleanup, err := resolveBuildDir(store.App{Branch: "feature"}, dir, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()

	// 模拟 maven 在导出目录里打出了 jar（真实情况是 mvn 干的）
	target := filepath.Join(buildDir, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(target, "app.jar")
	if err := os.WriteFile(jar, []byte("PK"), 0o644); err != nil {
		t.Fatal(err)
	}

	found, err := findJar(buildDir, "app.jar")
	if err != nil {
		t.Fatalf("应当能在导出目录里找到 jar：%v", err)
	}
	if found != jar {
		t.Fatalf("找到的 jar 路径不对：%q（期望 %q）", found, jar)
	}

	// 用户的工作目录里**没有**这个 jar —— 正好证明找的是导出目录而不是工作目录。
	if _, err := os.Stat(filepath.Join(dir, "target", "app.jar")); err == nil {
		t.Fatal("工作目录里不该有 target\\app.jar")
	}
}

// TestResolveBuildDirNoBranch 没选分支 —— 老行为，就地打包。
func TestResolveBuildDirNoBranch(t *testing.T) {
	dir := newBranchRepo(t)
	logf := func(level, format string, a ...any) {}

	got, cleanup, err := resolveBuildDir(store.App{}, dir, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()
	if got != dir {
		t.Fatalf("没选分支应当就地打包，实际 %q", got)
	}
}

// TestResolveBuildDirNotARepo 不是 Git 仓库 —— 退回就地打包，不该拦人。
func TestResolveBuildDirNotARepo(t *testing.T) {
	dir := t.TempDir()
	var logs []string
	logf := func(level, format string, a ...any) {
		logs = append(logs, level+": "+format)
	}

	got, cleanup, err := resolveBuildDir(store.App{Branch: "main"}, dir, logf)
	if err != nil {
		t.Fatalf("不是仓库不该报错：%v", err)
	}
	defer cleanup()
	if got != dir {
		t.Fatalf("应当退回就地打包，实际 %q", got)
	}
	if len(logs) == 0 {
		t.Fatal("应当记一条日志说明为什么没用分支")
	}
}

// TestResolveBuildDirMissingBranch 分支不存在 —— 报错说清楚，别让用户对着
// "Maven 打包失败" 发懵。
func TestResolveBuildDirMissingBranch(t *testing.T) {
	dir := newBranchRepo(t)
	logf := func(level, format string, a ...any) {}

	_, cleanup, err := resolveBuildDir(store.App{Branch: "no-such-branch"}, dir, logf)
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

// TestPlanBranchBuild 判断「这次要不要导分支副本」。
//
// 步骤条上「分支副本」那一格是**按这个判断结果**决定的，
// 所以判断必须准：同分支不该多出那一格，跨分支必须有。
func TestPlanBranchBuild(t *testing.T) {
	dir := newBranchRepo(t) // 当前在 main，还有个 feature 分支

	// 没指定分支 —— 不导
	p := planBranchBuild(store.App{}, dir)
	if p.NeedExport {
		t.Error("没指定分支就不该导副本")
	}

	// 就是当前分支 —— 不导（就地打包，带上你本地没提交的改动）
	p = planBranchBuild(store.App{Branch: "main"}, dir)
	if p.NeedExport {
		t.Error("同分支不该导副本")
	}
	if p.Current != "main" {
		t.Errorf("当前分支读错了：%q", p.Current)
	}
	if p.Reason == "" {
		t.Error("同分支也该有一句说明，界面上要显示")
	}

	// 别的分支 —— 要导
	p = planBranchBuild(store.App{Branch: "feature"}, dir)
	if !p.NeedExport {
		t.Error("跨分支应当导副本")
	}
	if p.Current != "main" || p.Target != "feature" {
		t.Errorf("分支读错了：本地 %q 目标 %q", p.Current, p.Target)
	}

	// 不是仓库 —— 不导，也不拦人
	p = planBranchBuild(store.App{Branch: "feature"}, t.TempDir())
	if p.NeedExport {
		t.Error("不是仓库不该导副本")
	}
	if p.Warn == "" {
		t.Error("读不到分支应当给一句警告")
	}
}