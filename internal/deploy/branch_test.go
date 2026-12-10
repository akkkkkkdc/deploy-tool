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

// TestResolveBuildDirSameBranch 选的就是当前分支 —— 打包在**工作目录的副本**里做，
// 副本里要带上你本地没提交的改动（跟以前就地打包的产物一样），
// 但绝不能在用户自己的工作目录里跑（会跟 IDE 抢 target/）。
func TestResolveBuildDirSameBranch(t *testing.T) {
	dir := newBranchRepo(t)
	var logs []string
	logf := func(level, format string, a ...any) {
		logs = append(logs, level+": "+format)
	}

	got, cleanup, err := resolveBuildDir(store.App{Branch: "main"}, dir, false, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()
	if got == dir {
		t.Fatal("打包不该在用户的工作目录里跑")
	}
	// 副本里要有未提交的改动
	if _, err := os.Stat(filepath.Join(got, "wip.txt")); err != nil {
		t.Fatalf("副本里应当带上未提交的文件：%v", err)
	}
	// 用户的工作目录原样不动
	if _, err := os.Stat(filepath.Join(dir, "wip.txt")); err != nil {
		t.Fatalf("用户的未提交文件不该被动：%v", err)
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

	got, cleanup, err := resolveBuildDir(store.App{Branch: "feature"}, dir, false, logf)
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

	buildDir, cleanup, err := resolveBuildDir(store.App{Branch: "feature"}, dir, false, logf)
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

// TestResolveBuildDirNoBranch 没选分支 —— 复制当前工作目录到临时副本，
// 不在用户的工作目录里跑。
func TestResolveBuildDirNoBranch(t *testing.T) {
	dir := newBranchRepo(t)
	logf := func(level, format string, a ...any) {}

	got, cleanup, err := resolveBuildDir(store.App{}, dir, false, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()
	if got == dir {
		t.Fatalf("没选分支也不该在用户的工作目录里跑，实际 %q", got)
	}
	if _, err := os.Stat(filepath.Join(got, "wip.txt")); err != nil {
		t.Fatalf("副本里应当带上未提交的文件：%v", err)
	}
}

// TestResolveBuildDirNotARepo 不是 Git 仓库 —— 退回复制工作目录，不该拦人。
func TestResolveBuildDirNotARepo(t *testing.T) {
	dir := t.TempDir()
	var logs []string
	logf := func(level, format string, a ...any) {
		logs = append(logs, level+": "+format)
	}

	got, cleanup, err := resolveBuildDir(store.App{Branch: "main"}, dir, false, logf)
	if err != nil {
		t.Fatalf("不是仓库不该报错：%v", err)
	}
	defer cleanup()
	if got == dir {
		t.Fatalf("应当复制到临时目录，实际还是 %q", got)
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

	_, cleanup, err := resolveBuildDir(store.App{Branch: "no-such-branch"}, dir, false, logf)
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

// TestPlanBranchBuild 判断「这次打包在哪儿做」。
//
// 步骤条上「临时副本」那一格是**按这个判断结果**决定的，所以判断必须准：
// 跨分支必须是导出分支（内容 = 该分支已提交的部分），
// 其余情况都是复制工作目录（内容 = 你当前工作目录，含未提交改动）。
func TestPlanBranchBuild(t *testing.T) {
	dir := newBranchRepo(t) // 当前在 main，还有个 feature 分支

	// 没指定分支 —— 复制工作目录
	p := planBranchBuild(store.App{}, dir, false)
	if p.NeedExport {
		t.Error("没指定分支就不该导分支副本")
	}
	if !p.NeedCopy {
		t.Error("没指定分支应当复制工作目录")
	}

	// 就是当前分支 —— 复制工作目录（带上你本地没提交的改动）
	p = planBranchBuild(store.App{Branch: "main"}, dir, false)
	if p.NeedExport {
		t.Error("同分支不该导分支副本")
	}
	if !p.NeedCopy {
		t.Error("同分支应当复制工作目录")
	}
	if p.Current != "main" {
		t.Errorf("当前分支读错了：%q", p.Current)
	}
	if p.Reason == "" {
		t.Error("同分支也该有一句说明，界面上要显示")
	}

	// 别的分支 —— 导出分支副本
	p = planBranchBuild(store.App{Branch: "feature"}, dir, false)
	if !p.NeedExport {
		t.Error("跨分支应当导副本")
	}
	if p.NeedCopy {
		t.Error("跨分支不该再复制工作目录")
	}
	if p.Current != "main" || p.Target != "feature" {
		t.Errorf("分支读错了：本地 %q 目标 %q", p.Current, p.Target)
	}

	// 不是仓库 —— 复制工作目录，不拦人
	p = planBranchBuild(store.App{Branch: "feature"}, t.TempDir(), false)
	if p.NeedExport {
		t.Error("不是仓库不该导副本")
	}
	if !p.NeedCopy {
		t.Error("不是仓库应当复制工作目录")
	}
	if p.Warn == "" {
		t.Error("读不到分支应当给一句警告")
	}
}

// TestPlanBranchBuildInPlace 就地打包（默认）—— 没指定分支 / 当前分支
// 都不复制工作目录，直接在原地打。
func TestPlanBranchBuildInPlace(t *testing.T) {
	dir := newBranchRepo(t) // 当前在 main，还有个 feature 分支

	// 没指定分支 —— 就地打包
	p := planBranchBuild(store.App{}, dir, true)
	if p.NeedExport || p.NeedCopy {
		t.Error("就地打包不该复制也不该导分支副本")
	}
	if !strings.Contains(p.Reason, "直接在当前工作目录打包") {
		t.Errorf("说明里应当说清是就地打包：%q", p.Reason)
	}

	// 就是当前分支 —— 还是就地打包
	p = planBranchBuild(store.App{Branch: "main"}, dir, true)
	if p.NeedExport || p.NeedCopy {
		t.Error("就地打包 + 当前分支不该复制也不该导副本")
	}
	if p.Reason == "" {
		t.Error("也该有一句说明")
	}

	// 跨分支 —— 两种模式都得导出（否则打出来的是当前分支的包）
	p = planBranchBuild(store.App{Branch: "feature"}, dir, true)
	if !p.NeedExport {
		t.Error("跨分支必须导副本，就地打包也不行")
	}
	if p.NeedCopy {
		t.Error("跨分支不该再复制工作目录")
	}
}

// TestResolveBuildDirInPlace 就地打包时 Maven 就跑在用户的工作目录里 ——
// 不复制几百 MB，省掉复制的时间（用户 12-10 的要求）。
func TestResolveBuildDirInPlace(t *testing.T) {
	dir := newBranchRepo(t)
	logf := func(level, format string, a ...any) {}

	got, cleanup, err := resolveBuildDir(store.App{}, dir, true, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()
	if got != dir {
		t.Fatalf("就地打包应当就在工作目录里跑，实际 %q", got)
	}
	// 工作目录原样不动（未提交的改动当然还在）
	if _, err := os.Stat(filepath.Join(dir, "wip.txt")); err != nil {
		t.Fatalf("用户的未提交文件不该被动：%v", err)
	}
}

// TestResolveBuildDirInPlaceOtherBranch 就地打包 + 跨分支 —— 仍然导出副本。
func TestResolveBuildDirInPlaceOtherBranch(t *testing.T) {
	dir := newBranchRepo(t)
	logf := func(level, format string, a ...any) {}

	got, cleanup, err := resolveBuildDir(store.App{Branch: "feature"}, dir, true, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()
	if got == dir {
		t.Fatal("跨分支不能在工作目录里打包")
	}
	b, err := os.ReadFile(filepath.Join(got, "version.txt"))
	if err != nil {
		t.Fatalf("导出的目录里没有 version.txt：%v", err)
	}
	if strings.TrimSpace(string(b)) != "2" {
		t.Fatalf("导出内容应当是 feature 的 version=2，实际 %q", b)
	}
}