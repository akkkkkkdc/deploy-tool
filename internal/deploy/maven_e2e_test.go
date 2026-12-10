package deploy

import (
	"archive/zip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deploytool/internal/store"
)

// TestE2ECrossBranchMavenBuild 真跑一次 Maven —— 这正是用户问的那句话：
// 「本地在 B 分支，程序里选了 A 分支，能不能打出 A 分支的 jar？」
//
// 前面那些用例只验到"导出的文件内容是对的"和"jar 能从导出目录里找到"，
// 这一条把中间那步（真的在导出目录里 mvn package）也补上：
// 打进 jar 里的必须是 A 分支的标记，既不是 main 的，也不是工作目录里
// 那个没提交的改动。
//
// 要真调 mvn，慢，而且依赖本机装了 mvn + jdk + 本地仓库里有插件，
// 所以**默认跳过**。要跑：
//
//	DT_E2E_MAVEN=1 go test -run TestE2ECrossBranchMavenBuild ./internal/deploy/
func TestE2ECrossBranchMavenBuild(t *testing.T) {
	if os.Getenv("DT_E2E_MAVEN") != "1" {
		t.Skip("要真调 maven —— 设 DT_E2E_MAVEN=1 再跑")
	}
	mavenHome, jdkHome := findToolchain(t)

	dir := newMavenRepo(t)
	logf := func(level, format string, a ...any) {}

	buildDir, cleanup, err := resolveBuildDir(store.App{Branch: "feature"}, dir, false, logf)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	defer cleanup()

	settings := store.Settings{
		MavenHome:    mavenHome,
		JDKHome:      jdkHome,
		MavenBatch:   true,
		MavenOffline: true, // 插件本地仓库里都有，别联网
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	cmd, err := buildMavenCmd(ctx, settings, "")
	if err != nil {
		t.Fatalf("拼 mvn 命令失败：%v", err)
	}
	cmd.Dir = buildDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("maven 打包失败：%v\n%s", err, out)
	}

	jar := findAnyJar(t, filepath.Join(buildDir, "target"))
	got := readJarEntry(t, jar, "marker.txt")
	if got != "feature" {
		t.Fatalf("jar 里应当是 feature 分支的内容（feature），实际 %q（jar=%s）", got, jar)
	}

	// 工作目录里那个没提交的改动绝不能混进来
	if _, err := os.Stat(filepath.Join(dir, "target", filepath.Base(jar))); err == nil {
		t.Fatal("用户工作目录里不该出现 target —— 打包是在导出目录里跑的")
	}
}

// ─── 工具链探测 ──────────────────────────────────────────────────────────────

// findToolchain 找本机的 maven 和 jdk。
func findToolchain(t *testing.T) (mavenHome, jdkHome string) {
	t.Helper()
	mvn, err := exec.LookPath("mvn.cmd")
	if err != nil {
		if mvn, err = exec.LookPath("mvn"); err != nil {
			t.Skip("本机没有 maven")
		}
	}
	mavenHome = filepath.Dir(filepath.Dir(mvn))

	javaExe, err := exec.LookPath("java.exe")
	if err != nil {
		if javaExe, err = exec.LookPath("java"); err != nil {
			t.Skip("本机没有 java")
		}
	}
	jdkHome = filepath.Dir(filepath.Dir(javaExe))
	return mavenHome, jdkHome
}

// newMavenRepo 建一个最小 Maven 工程仓库：
// main 分支的标记是 main，feature 分支的标记是 feature，
// 当前检出 main 且工作目录里有未提交的改动（标记被改成 wip）。
func newMavenRepo(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("本机没有 git")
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
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("pom.xml", `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.demo</groupId>
  <artifactId>branch-demo</artifactId>
  <version>1.0.0</version>
  <packaging>jar</packaging>
  <properties>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>
</project>
`)
	write("src/main/resources/marker.txt", "main\n")

	run("-c", "init.defaultBranch=main", "init")
	run("add", "-A")
	run("commit", "-m", "init")

	run("checkout", "-b", "feature")
	write("src/main/resources/marker.txt", "feature\n")
	run("add", "-A")
	run("commit", "-m", "feature change")

	run("checkout", "main")
	// 未提交的改动 —— 绝不能进到 feature 分支打出来的 jar 里
	write("src/main/resources/marker.txt", "wip\n")
	return dir
}

// findAnyJar 在 target 目录里随便找一个 jar。
func findAnyJar(t *testing.T, target string) string {
	t.Helper()
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatalf("读 target 目录失败：%v", err)
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".jar") {
			return filepath.Join(target, e.Name())
		}
	}
	t.Fatalf("target 目录里没有 jar：%s", target)
	return ""
}

// readJarEntry 从 jar 里读一个文本条目的内容。
func readJarEntry(t *testing.T, jar, entry string) string {
	t.Helper()
	r, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatalf("打不开 jar %s：%v", jar, err)
	}
	defer r.Close()
	for _, f := range r.File {
		if f.Name != entry {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("读 jar 条目失败：%v", err)
		}
		defer rc.Close()
		buf := make([]byte, 256)
		n, _ := rc.Read(buf)
		return strings.TrimSpace(string(buf[:n]))
	}
	t.Fatalf("jar 里没有 %s 这个条目（%s）", entry, jar)
	return ""
}
