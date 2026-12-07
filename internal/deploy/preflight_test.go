package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deploytool/internal/sshx"
	"deploytool/internal/store"
)

// hasIssue 找标题里含 sub 的那条问题。
func hasIssue(pf PreflightResult, sub string) (Issue, bool) {
	for _, it := range pf.Issues {
		if strings.Contains(it.Title, sub) {
			return it, true
		}
	}
	return Issue{}, false
}

// titlesOf 把所有标题拼起来，失败时好打印。
func titlesOf(pf PreflightResult) string {
	var b []string
	for _, it := range pf.Issues {
		b = append(b, it.Title)
	}
	return strings.Join(b, " | ")
}

// makeProject 造一个带 pom.xml 的假 Maven 工程。
func makeProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pom.xml"), []byte("<project/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// makeFakeToolchain 造一个假的 JDK / Maven 目录（只有预检看的那个可执行文件）。
func makeFakeToolchain(t *testing.T) (jdk, mvn string) {
	t.Helper()
	root := t.TempDir()
	jdk = filepath.Join(root, "jdk")
	mvn = filepath.Join(root, "maven")
	for _, d := range []string{jdk, mvn} {
		if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(jdk, "bin", javaExeName()), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jdk, "bin", javacExeName()), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mvn, "bin", "mvn.cmd"), []byte("@echo off"), 0o755); err != nil {
		t.Fatal(err)
	}
	return jdk, mvn
}

// TestPreflightEmptyApp 全空的配置要把该说的都说全，不能只报一项。
func TestPreflightEmptyApp(t *testing.T) {
	// 清空 PATH，让 LookPath 必然失败 —— 否则测出来的结果取决于跑测试的机器。
	t.Setenv("PATH", "")

	pf := preflightFull(store.App{}, store.Settings{}, "")

	want := []string{
		"应用名称为空",
		"应用没有关联服务器",
		"Jar 包名未填写",
		"本地项目路径未填写",
		"没有可用的 JDK",
		"没有可用的 Maven",
	}
	for _, w := range want {
		it, ok := hasIssue(pf, w)
		if !ok {
			t.Fatalf("缺少预检项 %q，实际有：%s", w, titlesOf(pf))
		}
		if it.Level != LevelErr {
			t.Errorf("%q 的级别应为 err，实际 %q", w, it.Level)
		}
		if it.Fix == "" {
			t.Errorf("%q 必须给出「去哪改」的指引", w)
		}
	}
	if pf.Errs < len(want) {
		t.Errorf("错误项数 %d 少于期望的 %d", pf.Errs, len(want))
	}
	if !pf.Failed() {
		t.Error("全空配置必须判定为未通过")
	}
}

// TestPreflightNoScriptIsNotAnError 没填启动脚本不是错误 —— 会走默认启动。
func TestPreflightNoScriptIsNotAnError(t *testing.T) {
	proj := makeProject(t)
	jdk, mvn := makeFakeToolchain(t)

	pf := preflightFull(
		store.App{
			Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
			JarName: "a.jar", LocalProjectPath: proj, // 故意不填 ShName
		},
		store.Settings{JDKHome: jdk, MavenHome: mvn},
		"pw",
	)

	it, ok := hasIssue(pf, "未填写启动脚本")
	if !ok {
		t.Fatalf("应当提示「未填写启动脚本」，实际有：%s", titlesOf(pf))
	}
	if it.Level != LevelInfo {
		t.Errorf("没填脚本应是 info（不拦人），实际 %q", it.Level)
	}
	if pf.Failed() {
		t.Error("没填启动脚本不该拦下部署")
	}
}

// TestPreflightInvalidToolchainPaths 配了但路径无效 —— 这是最容易让人懵的情况
// （Maven 自己只会报一句英文的 JAVA_HOME is not defined correctly）。
func TestPreflightInvalidToolchainPaths(t *testing.T) {
	proj := makeProject(t)
	bad := filepath.Join(t.TempDir(), "not-exist")

	pf := preflightFull(
		store.App{
			Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
			JarName: "a.jar", ShName: "start.sh", LocalProjectPath: proj,
		},
		store.Settings{JDKHome: bad, MavenHome: bad},
		"pw",
	)

	jdk, ok := hasIssue(pf, "JDK 路径无效")
	if !ok {
		t.Fatalf("应当报出 JDK 路径无效，实际有：%s", titlesOf(pf))
	}
	if jdk.Level != LevelErr || !strings.Contains(jdk.Detail, bad) {
		t.Errorf("JDK 路径无效这一条不对: %+v", jdk)
	}
	mvn, ok := hasIssue(pf, "Maven 路径无效")
	if !ok {
		t.Fatalf("应当报出 Maven 路径无效，实际有：%s", titlesOf(pf))
	}
	if mvn.Level != LevelErr || !strings.Contains(mvn.Detail, bad) {
		t.Errorf("Maven 路径无效这一条不对: %+v", mvn)
	}
	if !pf.Failed() {
		t.Error("路径无效必须判定为未通过")
	}
}

// TestPreflightAllConfigured 全部配好时不该有任何错误。
func TestPreflightAllConfigured(t *testing.T) {
	proj := makeProject(t)
	jdk, mvn := makeFakeToolchain(t)
	repo := t.TempDir()

	pf := preflightFull(
		store.App{
			Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
			JarName: "a.jar", ShName: "start.sh", LocalProjectPath: proj,
		},
		store.Settings{JDKHome: jdk, MavenHome: mvn, MavenRepo: repo},
		"pw",
	)

	if pf.Failed() {
		t.Fatalf("全部配好时不该有错误，实际：%s", titlesOf(pf))
	}
	if pf.Errs != 0 {
		t.Errorf("错误项数应为 0，实际 %d（%s）", pf.Errs, titlesOf(pf))
	}
	// 项目路径 / JDK / Maven 三项都应确认可用
	for _, want := range []string{"本地项目路径可用", "JDK 路径可用", "Maven 路径可用"} {
		it, ok := hasIssue(pf, want)
		if !ok {
			t.Fatalf("缺少确认项 %q，实际有：%s", want, titlesOf(pf))
		}
		if it.Level != LevelOk {
			t.Errorf("%q 的级别应为 ok，实际 %q", want, it.Level)
		}
	}
}

// TestPreflightMissingPassword 没填密码要报出来。
func TestPreflightMissingPassword(t *testing.T) {
	proj := makeProject(t)
	pf := preflightFull(
		store.App{
			Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
			JarName: "a.jar", ShName: "start.sh", LocalProjectPath: proj,
		},
		store.Settings{}, "",
	)
	it, ok := hasIssue(pf, "没有可用凭据")
	if !ok {
		t.Fatalf("应当报出没有可用凭据，实际有：%s", titlesOf(pf))
	}
	if it.Level != LevelErr {
		t.Errorf("凭据这一条应为 err，实际 %q", it.Level)
	}
}

// TestPreflightPrivateKeyCountsAsCredential 只有私钥没有密码时不该报错。
//
// 私钥认证是后加的能力 —— 预检不能还按老规矩说"没填密码"。
func TestPreflightPrivateKeyCountsAsCredential(t *testing.T) {
	proj := makeProject(t)
	pf := Preflight(
		store.App{
			Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
			JarName: "a.jar", ShName: "start.sh", LocalProjectPath: proj,
		},
		store.Settings{},
		sshx.Auth{PrivateKey: "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n-----END OPENSSH PRIVATE KEY-----"},
		ModeFull,
	)
	if _, ok := hasIssue(pf, "没有可用凭据"); ok {
		t.Fatalf("配了私钥就不该报没有凭据，实际有：%s", titlesOf(pf))
	}
}

// TestPreflightBlocksBeforeSSH 关键行为：预检不通过时**根本不去连服务器**。
//
// 这是这一轮的核心 —— 没有预检时用户看到的第一个错是
// 「SSH 连接失败：… 目标计算机积极拒绝」，跟环境没配好八竿子打不着。
func TestPreflightBlocksBeforeSSH(t *testing.T) {
	proj := makeProject(t)

	var lines []string
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res := Run(ctx, Options{
		App: store.App{
			Name: "应用", ServerID: 1, IP: "127.0.0.1", Port: 22, Username: "root",
			JarName: "a.jar", ShName: "start.sh", LocalProjectPath: proj,
		},
		Auth:     sshx.Auth{Password: "pw"},
		Settings: store.Settings{JDKHome: filepath.Join(t.TempDir(), "nope")},
		Log: func(level, text string) {
			lines = append(lines, level+"|"+text)
		},
		Progress: func(int, string) {},
	})

	if res.OK {
		t.Fatal("预检没通过就不该开始部署")
	}
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "正在连接") {
		t.Errorf("预检不通过时不该去连服务器，实际日志：\n%s", joined)
	}
	if !strings.Contains(joined, "环境预检") {
		t.Errorf("日志里应当出现环境预检，实际：\n%s", joined)
	}
	if !strings.Contains(joined, "JDK 路径无效") {
		t.Errorf("日志里应当指出 JDK 路径无效，实际：\n%s", joined)
	}
	if !strings.Contains(joined, "环境预检未通过") {
		t.Errorf("结论行应当说明预检未通过，实际：\n%s", joined)
	}
	// 修复指引也要在日志里
	if !strings.Contains(joined, "→") {
		t.Errorf("预检应当给出「去哪改」的指引，实际：\n%s", joined)
	}
}

// TestPreflightMavenRepoPaths 本地仓库：不存在但上级在 → 警告；上级也不在 → 错误。
func TestPreflightMavenRepoPaths(t *testing.T) {
	proj := makeProject(t)
	app := store.App{
		Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
		JarName: "a.jar", ShName: "start.sh", LocalProjectPath: proj,
	}

	// 上级存在，目录本身不存在 → 警告（Maven 会自己建）
	repo := filepath.Join(t.TempDir(), "repo")
	pf := preflightFull(app, store.Settings{MavenRepo: repo}, "pw")
	it, ok := hasIssue(pf, "本地仓库目录不存在")
	if !ok {
		t.Fatalf("应当报出本地仓库目录不存在，实际有：%s", titlesOf(pf))
	}
	if it.Level != LevelWarn {
		t.Errorf("这一条应为 warn，实际 %q", it.Level)
	}
	if pf.Failed() {
		t.Error("Maven 能自己建目录，不该判定为未通过")
	}

	// 上级也不存在 → 错误（Maven 建不出来）
	repo2 := filepath.Join(t.TempDir(), "no", "such", "repo")
	pf2 := preflightFull(app, store.Settings{MavenRepo: repo2}, "pw")
	it2, ok := hasIssue(pf2, "上级目录不存在")
	if !ok {
		t.Fatalf("应当报出上级目录不存在，实际有：%s", titlesOf(pf2))
	}
	if it2.Level != LevelErr {
		t.Errorf("这一条应为 err，实际 %q", it2.Level)
	}
	if !pf2.Failed() {
		t.Error("上级目录不存在时必须判定为未通过")
	}
}

// TestPreflightJREInsteadOfJDK 只装了 JRE（没有 javac）要提醒 ——
// 但**不能拦人**：有的工程压根没源码要编译，JRE 也够用。
func TestPreflightJREInsteadOfJDK(t *testing.T) {
	proj := makeProject(t)
	jre := filepath.Join(t.TempDir(), "jre")
	if err := os.MkdirAll(filepath.Join(jre, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jre, "bin", javaExeName()), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}

	pf := preflightFull(
		store.App{
			Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
			JarName: "a.jar", ShName: "start.sh", LocalProjectPath: proj,
		},
		store.Settings{JDKHome: jre},
		"pw",
	)
	it, ok := hasIssue(pf, "不是 JDK")
	if !ok {
		t.Fatalf("应当提醒这是 JRE 不是 JDK，实际有：%s", titlesOf(pf))
	}
	if it.Level != LevelWarn {
		t.Errorf("JRE 这一条应是 warn，实际 %q", it.Level)
	}
	if pf.Failed() {
		t.Error("只是 JRE 不该拦下部署")
	}
}

// TestLogPreflightOutput 日志格式：标记 + 标题 + 缩进的修复指引。
func TestLogPreflightOutput(t *testing.T) {
	var lines []string
	LogPreflight(func(level, text string) {
		lines = append(lines, level+"|"+text)
	}, PreflightResult{
		Issues: []Issue{
			{Level: LevelErr, Title: "JDK 路径无效", Detail: "：C:\\nope", Fix: "在「设置」里改"},
			{Level: LevelOk, Title: "本地项目路径可用", Detail: "：D:\\work"},
		},
		Errs: 1,
	})

	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "✗ JDK 路径无效：C:\\nope") {
		t.Errorf("错误项格式不对：\n%s", joined)
	}
	if !strings.Contains(joined, "✓ 本地项目路径可用：D:\\work") {
		t.Errorf("确认项格式不对：\n%s", joined)
	}
	if !strings.Contains(joined, "→ 在「设置」里改") {
		t.Errorf("修复指引不对：\n%s", joined)
	}
}

// preflightFull 是测试里的便捷封装：现有用例全部是完整部署场景。
// 只重启 / 回滚这些不碰本地工程的模式，另有用例直接调 Preflight 传 mode。
func preflightFull(app store.App, s store.Settings, password string) PreflightResult {
	return Preflight(app, s, sshx.Auth{Password: password}, ModeFull)
}

// TestPreflightRestartSkipsLocal 只重启 / 回滚不碰本地工程 ——
// 这时候不该还去挑「本地项目路径不存在」「没有 JDK」的毛病。
func TestPreflightRestartSkipsLocal(t *testing.T) {
	t.Setenv("PATH", "")

	for _, mode := range []Mode{ModeRestart, ModeRollback} {
		pf := Preflight(store.App{
			Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
			JarName: "a.jar", ShName: "start.sh",
			// 故意留空 / 留错：本地工程在只重启时根本用不上
			LocalProjectPath: "",
		}, store.Settings{}, sshx.Auth{Password: "pw"}, mode)

		if pf.Failed() {
			t.Fatalf("%s 模式不该因为本地工程配置拦下部署，实际：%s", mode, titlesOf(pf))
		}
		for _, unwanted := range []string{"本地项目路径", "JDK", "Maven"} {
			if _, ok := hasIssue(pf, unwanted); ok {
				t.Errorf("%s 模式不该出现 %q 这一类检查", mode, unwanted)
			}
		}
	}
}

// TestPreflightUploadStillChecksProject 只上传不打包 ——
// 本地工程目录必须有（要定位 jar），但 JDK / Maven 用不上，不该拦。
func TestPreflightUploadStillChecksProject(t *testing.T) {
	t.Setenv("PATH", "")

	// 本地路径没填 → 必须拦。
	pf := Preflight(store.App{
		Name: "应用", ServerID: 1, IP: "192.168.1.1", Port: 22, Username: "root",
		JarName: "a.jar", ShName: "start.sh",
	}, store.Settings{}, sshx.Auth{Password: "pw"}, ModeUpload)
	if !pf.Failed() {
		t.Fatal("只上传模式下本地项目路径没填必须拦下 —— 否则定位不到 jar")
	}
	if _, ok := hasIssue(pf, "JDK"); ok {
		t.Error("只上传模式不打包，不该检查 JDK")
	}
	if _, ok := hasIssue(pf, "Maven"); ok {
		t.Error("只上传模式不打包，不该检查 Maven")
	}
}
