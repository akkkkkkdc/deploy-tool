package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// 这一组盯的是「打包不再在用户自己的工作目录里做」。
//
// 就地打包会在用户的工作目录里跑 mvn package，默认还带 clean ——
// 会把 target/ 整个删掉。用户开着 IDEA 的时候，这就是在跟 IDE 抢同一个目录。
// 现在一律复制到临时副本里编译。

// TestCopyWorkTreeKeepsUncommitted 副本里要带上未提交的改动 ——
// 跟以前就地打包的产物保持一致，不然用户会觉得"包不对"。
func TestCopyWorkTreeKehpsUncommitted(t *testing.T) {
	src := t.TempDir()
	write := func(rel, content string) {
		full := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pom.xml", "<project/>")
	write("src/main/resources/application.yaml", "port: 9500\n")
	write("wip.txt", "未提交的改动")
	write("target/app.jar", "旧产物")
	write(".idea/workspace.xml", "<xml/>")

	dst, cleanup, err := CopyWorkTree(src)
	if err != nil {
		t.Fatalf("复制不该报错：%v", err)
	}
	defer cleanup()

	// 普通文件在
	if _, err := os.Stat(filepath.Join(dst, "pom.xml")); err != nil {
		t.Fatalf("副本里应当有 pom.xml：%v", err)
	}
	// 子目录里的文件也在
	b, err := os.ReadFile(filepath.Join(dst, "src", "main", "resources", "application.yaml"))
	if err != nil {
		t.Fatalf("副本里应当有子目录下的文件：%v", err)
	}
	if string(b) != "port: 9500\n" {
		t.Fatalf("文件内容不对：%q", b)
	}
	// 未提交的改动也在
	if _, err := os.Stat(filepath.Join(dst, "wip.txt")); err != nil {
		t.Fatalf("副本里应当带上未提交的文件：%v", err)
	}
	// target/ 不该被复制
	if _, err := os.Stat(filepath.Join(dst, "target")); err == nil {
		t.Fatal("target/ 不该被复制进副本")
	}
	// .idea 不该被复制
	if _, err := os.Stat(filepath.Join(dst, ".idea")); err == nil {
		t.Fatal(".idea/ 不该被复制进副本")
	}
	// 用户自己的工作目录一点没动
	if _, err := os.Stat(filepath.Join(src, "target", "app.jar")); err != nil {
		t.Fatalf("用户的工作目录不该被动：%v", err)
	}
}

// TestCopyWorkTreeSubdirectoryProject 多模块工程：项目是仓库里的一个子目录时，
// 副本里必须保留同样的相对位置 —— 父 pom（../pom.xml）在项目目录外面，
// 只复制项目目录 maven 就找不到它了。
func TestCopyWorkTreeSubdirectoryProject(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("本机没有 git，跳过")
	}
	root := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command(git, args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+filepath.Join(root, "no-global-config"),
			"GIT_CONFIG_SYSTEM="+filepath.Join(root, "no-system-config"),
			"GIT_AUTHOR_NAME=dt", "GIT_AUTHOR_EMAIL=dt@example.com",
			"GIT_COMMITTER_NAME=dt", "GIT_COMMITTER_EMAIL=dt@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败：%v\n%s", args, err, out)
		}
	}
	write := func(rel, content string) {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pom.xml", "<project><modules><module>svc</module></modules></project>")
	write("svc/pom.xml", "<project><parent><relativePath>../pom.xml</relativePath></parent></project>")
	run("-c", "init.defaultBranch=main", "init")
	run("add", "-A")
	run("commit", "-m", "init")

	svc := filepath.Join(root, "svc")
	dst, cleanup, err := CopyWorkTree(svc)
	if err != nil {
		t.Fatalf("复制不该报错：%v", err)
	}
	defer cleanup()

	// 副本里的项目目录位置要跟原来一致（basename 一致、里面有 pom.xml）
	if filepath.Base(dst) != "svc" {
		t.Fatalf("副本里的项目目录位置不对：%q", dst)
	}
	if _, err := os.Stat(filepath.Join(dst, "pom.xml")); err != nil {
		t.Fatalf("副本里应当有项目的 pom.xml：%v", err)
	}
	// 父 pom 也要在 —— maven 靠 ../pom.xml 找它
	parent := filepath.Join(filepath.Dir(dst), "pom.xml")
	if _, err := os.Stat(parent); err != nil {
		t.Fatalf("副本里应当保留父 pom（%s）：%v", parent, err)
	}
}

// TestCopyWorkTreeKeepsGitWhenPluginNeedsIt 工程里用了 git-commit-id 这类插件时，
// .git 也要复制过去 —— 否则 Maven 拿不到 git 信息，构建直接失败。
func TestCopyWorkTreeKeepsGitWhenPluginNeedsIt(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "pom.xml"),
		[]byte("<project><build><plugins><plugin><artifactId>git-commit-id-plugin</artifactId></plugin></plugins></build></project>"),
		0o644); err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(src, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dst, cleanup, err := CopyWorkTree(src)
	if err != nil {
		t.Fatalf("复制不该报错：%v", err)
	}
	defer cleanup()
	if _, err := os.Stat(filepath.Join(dst, ".git", "HEAD")); err != nil {
		t.Fatalf("用了 git 插件时副本里应当有 .git：%v", err)
	}
}

// TestCopyWorkTreeNotAProject 路径不存在时要报错说清楚。
func TestCopyWorkTreeNotAProject(t *testing.T) {
	_, cleanup, err := CopyWorkTree(filepath.Join(t.TempDir(), "no-such-dir"))
	if cleanup != nil {
		cleanup()
	}
	if err == nil {
		t.Fatal("目录不存在时应当报错")
	}
}

// TestCopyWorkTreeCleansUp 清理函数要把临时目录删掉。
func TestCopyWorkTreeCleansUp(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst, cleanup, err := CopyWorkTree(src)
	if err != nil {
		t.Fatalf("复制不该报错：%v", err)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("清理不该报错：%v", err)
	}
	if _, err := os.Stat(dst); err == nil {
		t.Fatal("清理之后临时目录不该还在")
	}
}
