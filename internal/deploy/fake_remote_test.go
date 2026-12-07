package deploy

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deploytool/internal/fakeserver"
	"deploytool/internal/sshx"
)

// 这台假服务器是给「远端日志」功能做端到端验证用的。
//
// 之前这块只有纯函数级的单测：路径校验、编码判断、排序 ——
// 但 ListRemoteLogFiles / ReadRemoteLogTail / CheckRemoteProcess
// 真正要跟 SSH+SFTP 打交道，那部分一次都没跑过。
//
// 这里在进程内起一台真的 SSH 服务器（internal/fakeserver），
// 远端目录结构就是用户截图里的那个形状：
//
//	<部署目录>/
//	  logs/
//	    bak/
//	    industry-error.log
//	    industry-success.log
//	    industry-debug.log
//	  application.pid
//	  deploy.txt
//	  industry.jar
//
// 注意：测试只读不写，绝不碰用户真实的服务器配置。

const (
	fakeUser = "deployer"
	fakePass = "s3cret"
)

// dialFake 连到假服务器。
func dialFake(t *testing.T, fr *fakeserver.Server) *sshx.Conn {
	t.Helper()
	conn, _, err := sshx.Dial("127.0.0.1", fr.Port(), fakeUser, sshx.Auth{Password: fakePass},
		15*time.Second, func(string) error { return nil })
	if err != nil {
		t.Fatalf("连假服务器失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func mustWrite(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败 %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("写文件失败 %s: %v", path, err)
	}
}

func mustWriteText(t *testing.T, path, content string) {
	t.Helper()
	mustWrite(t, path, []byte(content))
}

// buildFakeTree 按用户截图的形状搭出远端目录。
func buildFakeTree(t *testing.T) (appDir string) {
	t.Helper()
	root := t.TempDir()
	appDir = filepath.Join(root, "app")

	mustWriteText(t, filepath.Join(appDir, "logs", "industry-error.log"),
		"2026-12-07 10:00:01 ERROR 应用启动失败\n"+
			"java.lang.NullPointerException: 参数为空\n"+
			"2026-12-07 10:00:02 ERROR 重试一次\n")
	mustWriteText(t, filepath.Join(appDir, "logs", "industry-success.log"),
		"2026-12-07 10:00:03 INFO 部署成功\n")
	mustWriteText(t, filepath.Join(appDir, "logs", "industry-debug.log"),
		"2026-12-07 10:00:00 DEBUG 开始部署\n")
	// 按天滚动的历史日志：名字带日期，是历史不是当前。
	mustWriteText(t, filepath.Join(appDir, "logs", "industry-error-2026-12-05.log"),
		"2026-12-05 10:00:01 ERROR 昨天的错误\n")
	mustWriteText(t, filepath.Join(appDir, "logs", "bak", "industry-error.log.20241201"),
		"2024-12-01 09:00:00 ERROR 老的错误\n")
	mustWriteText(t, filepath.Join(appDir, "logs", "bak", "industry-error-2026-12-04.log"),
		"2026-12-04 10:00:01 ERROR 前天的错误\n")
	mustWriteText(t, filepath.Join(appDir, "application.pid"), "12345\n")
	mustWriteText(t, filepath.Join(appDir, "deploy.txt"), "部署记录\n")
	mustWriteText(t, filepath.Join(appDir, "industry.jar"), "假装是个 jar")
	return appDir
}

// TestListRemoteLogFilesAgainstFakeServer 列表必须认得出用户那两份日志。
func TestListRemoteLogFilesAgainstFakeServer(t *testing.T) {
	appDir := buildFakeTree(t)
	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	files, err := ListRemoteLogFiles(conn, fakeserver.RemotePath(appDir))
	if err != nil {
		t.Fatalf("列远端日志失败: %v", err)
	}

	byPath := map[string]RemoteLogFile{}
	for _, f := range files {
		byPath[f.Path] = f
	}

	want := []string{
		"logs/industry-error.log",
		"logs/industry-success.log",
		"logs/industry-debug.log",
		"logs/industry-error-2026-12-05.log",
		"logs/bak/industry-error.log.20241201",
		"logs/bak/industry-error-2026-12-04.log",
	}
	for _, p := range want {
		if _, ok := byPath[p]; !ok {
			t.Errorf("应该列出来 %q，实际列了 %v", p, keysOf(byPath))
		}
	}

	// 不是日志的一律不要列。
	for _, p := range []string{"deploy.txt", "industry.jar", "application.pid"} {
		if _, ok := byPath[p]; ok {
			t.Errorf("%q 不该出现在日志列表里", p)
		}
	}

	// 错误日志要标成 error，成功日志标成 success。
	if k := byPath["logs/industry-error.log"].Kind; k != "error" {
		t.Errorf("industry-error.log 的 kind 应为 error，实际 %q", k)
	}
	if k := byPath["logs/industry-success.log"].Kind; k != "success" {
		t.Errorf("industry-success.log 的 kind 应为 success，实际 %q", k)
	}
	if k := byPath["logs/bak/industry-error.log.20241201"].Kind; k != "error" {
		t.Errorf("归档目录里的错误日志 kind 应为 error，实际 %q", k)
	}

	// 大小要来自远端 stat，不是猜的。
	if sz := byPath["logs/industry-error.log"].Size; sz != int64(len(
		"2026-12-07 10:00:01 ERROR 应用启动失败\n"+
			"java.lang.NullPointerException: 参数为空\n"+
			"2026-12-07 10:00:02 ERROR 重试一次\n")) {
		t.Errorf("文件大小不对：%d", sz)
	}

	// 当前正在写的那几份不该被标成归档。
	for _, p := range []string{
		"logs/industry-error.log",
		"logs/industry-success.log",
		"logs/industry-debug.log",
	} {
		if byPath[p].Archived {
			t.Errorf("%q 是当前日志，不该标成归档", p)
		}
	}

	// 历史（bak/ 里的、按天滚动的）要标成归档 —— 界面默认不列它们。
	for _, p := range []string{
		"logs/bak/industry-error.log.20241201",
		"logs/bak/industry-error-2026-12-04.log",
		"logs/industry-error-2026-12-05.log",
	} {
		if !byPath[p].Archived {
			t.Errorf("%q 是历史日志，该标成归档", p)
		}
	}
}

// TestReadRemoteLogTailAgainstFakeServer 读出来的内容要对得上。
func TestReadRemoteLogTailAgainstFakeServer(t *testing.T) {
	appDir := buildFakeTree(t)
	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)
	dir := fakeserver.RemotePath(appDir)

	content, err := ReadRemoteLogTail(conn, dir, "logs/industry-error.log", 0)
	if err != nil {
		t.Fatalf("读远端日志失败: %v", err)
	}
	if !strings.Contains(content.Content, "NullPointerException") {
		t.Errorf("内容不对：%q", content.Content)
	}
	if content.Encoding != "utf-8" {
		t.Errorf("编码应为 utf-8，实际 %q", content.Encoding)
	}
	if content.Truncated {
		t.Errorf("小文件不该标记为截断")
	}
	if content.Lines != 3 {
		t.Errorf("行数应为 3，实际 %d（%q）", content.Lines, content.Content)
	}
	if content.TotalSize <= 0 {
		t.Errorf("总大小不该是 0")
	}
}

// TestReadRemoteLogTailTruncated 大文件只取尾部，并且丢掉被切开的首行。
func TestReadRemoteLogTailTruncated(t *testing.T) {
	appDir := buildFakeTree(t)

	var sb strings.Builder
	for i := 0; i < 500; i++ {
		sb.WriteString(fmt.Sprintf("2026-12-07 10:%02d:%02d INFO 第 %d 行日志\n", i/60%60, i%60, i))
	}
	mustWriteText(t, filepath.Join(appDir, "logs", "big.log"), sb.String())

	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)
	dir := fakeserver.RemotePath(appDir)

	content, err := ReadRemoteLogTail(conn, dir, "logs/big.log", 1024)
	if err != nil {
		t.Fatalf("读远端日志失败: %v", err)
	}
	if !content.Truncated {
		t.Errorf("取了尾部就该标记为截断")
	}
	if content.TotalSize <= 1024 {
		t.Errorf("总大小应大于 1024，实际 %d", content.TotalSize)
	}
	if !strings.Contains(content.Content, "第 499 行日志") {
		t.Errorf("尾部内容不对：%q", content.Content[len(content.Content)-80:])
	}
	// 首行可能是被切开的半行，不能把它整行留在结果里。
	for _, line := range strings.Split(strings.TrimSpace(content.Content), "\n") {
		if strings.Contains(line, "INFO 第") && !strings.Contains(line, "第 4") {
			t.Errorf("不该出现被切开的行：%q", line)
		}
	}
}

// TestReadRemoteLogTailGBK GBK 编码的日志也要能读出来。
func TestReadRemoteLogTailGBK(t *testing.T) {
	appDir := buildFakeTree(t)
	// 「中文日志」在 GBK 下：D6D0 CEC4 C8D5 D6BE
	mustWrite(t, filepath.Join(appDir, "logs", "gbk.log"),
		[]byte{0xd6, 0xd0, 0xce, 0xc4, 0xc8, 0xd5, 0xd6, 0xbe, '\n'})

	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	content, err := ReadRemoteLogTail(conn, fakeserver.RemotePath(appDir), "logs/gbk.log", 0)
	if err != nil {
		t.Fatalf("读远端日志失败: %v", err)
	}
	if content.Encoding != "gbk" {
		t.Errorf("编码应为 gbk，实际 %q", content.Encoding)
	}
	if strings.TrimSpace(content.Content) != "中文日志" {
		t.Errorf("内容不对：%q", content.Content)
	}
}

// TestReadRemoteLogTailKeepsLast200Lines 超过 200 行只留最后 200 行。
//
// 用户 12-07 明确要求：右侧只展示日志的最后 200 行。
// 这里用真 SSH + SFTP 跑一遍完整链路，确认不是只改了纯函数。
func TestReadRemoteLogTailKeepsLast200Lines(t *testing.T) {
	appDir := buildFakeTree(t)

	var sb strings.Builder
	for i := 1; i <= 500; i++ {
		sb.WriteString(fmt.Sprintf("2026-12-07 10:00:00 INFO 第 %d 行日志\n", i))
	}
	mustWriteText(t, filepath.Join(appDir, "logs", "big.log"), sb.String())

	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	// maxBytes = 0 -> 整个文件都读回来，再按行数裁
	content, err := ReadRemoteLogTail(conn, fakeserver.RemotePath(appDir), "logs/big.log", 0)
	if err != nil {
		t.Fatalf("读远端日志失败: %v", err)
	}
	if !content.LineTruncated {
		t.Fatalf("500 行应该被裁到 200 行")
	}
	if content.Lines != 200 {
		t.Fatalf("应该留 200 行，实际 %d", content.Lines)
	}
	if content.MaxLines != 200 {
		t.Fatalf("行数上限应是 200，实际 %d", content.MaxLines)
	}
	// 第一行是第 301 行，最后一行是第 500 行
	if !strings.Contains(content.Content, "第 301 行日志") {
		t.Fatalf("应该从第 301 行开始：%q", content.Content[:60])
	}
	if !strings.Contains(content.Content, "第 500 行日志") {
		t.Fatalf("应该到第 500 行结束")
	}
	if strings.Contains(content.Content, "第 300 行日志") {
		t.Fatalf("第 300 行不该留下")
	}
	if got := strings.Count(content.Content, "\n"); got != 200 {
		t.Fatalf("换行数应为 200，实际 %d", got)
	}
	// 文件没被按字节截断（整个文件都读了），所以 truncated 是 false
	if content.Truncated {
		t.Fatalf("整个文件都读了，不该标成字节截断")
	}
}

// TestCheckRemoteProcessAgainstFakeServer 进程在不在要真的问出来。
func TestCheckRemoteProcessAgainstFakeServer(t *testing.T) {
	appDir := buildFakeTree(t)
	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)
	dir := fakeserver.RemotePath(appDir)

	st := CheckRemoteProcess(conn, dir, "industry.jar")
	if st.PID != 12345 {
		t.Errorf("pid 应为 12345，实际 %d（%q）", st.PID, st.Note)
	}
	if !st.Alive {
		t.Errorf("进程应当是活的：%q", st.Note)
	}
	if st.PIDFile != "application.pid" {
		t.Errorf("pid 文件名不对：%q", st.PIDFile)
	}
	if st.Source != "pid 文件" {
		t.Errorf("有 pid 文件时依据应当是「pid 文件」，实际 %q", st.Source)
	}

	// 有 pid 文件就不该再费劲扫进程 —— 只应该发过 kill -0。
	for _, cmd := range fr.Executed() {
		if !strings.Contains(cmd, "kill -0") {
			t.Errorf("不该执行别的命令：%q", cmd)
		}
	}
}

// TestCheckRemoteProcessDead pid 文件还在但进程没了。
func TestCheckRemoteProcessDead(t *testing.T) {
	appDir := buildFakeTree(t)
	fr, err := fakeserver.Start(filepath.Dir(appDir), 99999) // 99999 不在存活名单里
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	st := CheckRemoteProcess(conn, fakeserver.RemotePath(appDir), "industry.jar")
	if st.Alive {
		t.Errorf("进程不该是活的")
	}
	if st.PID != 12345 {
		t.Errorf("pid 应为 12345，实际 %d", st.PID)
	}
	if !strings.Contains(st.Note, "已经不在") {
		t.Errorf("提示不对：%q", st.Note)
	}
}

// TestCheckRemoteProcessNoPID 没有 pid 文件 —— 改按进程扫。
//
// 这一条是新增能力的关键：工具自带的启动脚本模板就是按端口找进程的，
// 很多用户的部署目录里根本没有 pid 文件。只认 pid 文件的话，
// 对这些用户永远只能回答「不知道」。
func TestCheckRemoteProcessNoPID(t *testing.T) {
	appDir := buildFakeTree(t)
	if err := os.Remove(filepath.Join(appDir, "application.pid")); err != nil {
		t.Fatalf("删 pid 文件失败: %v", err)
	}
	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	st := CheckRemoteProcess(conn, fakeserver.RemotePath(appDir), "industry.jar")
	if !st.Alive {
		t.Errorf("扫到进程就该说它活着：%q", st.Note)
	}
	if st.PID != 12345 {
		t.Errorf("pid 应为 12345，实际 %d", st.PID)
	}
	if st.Source != "进程扫描" {
		t.Errorf("没有 pid 文件时依据应当是「进程扫描」，实际 %q", st.Source)
	}
	if len(st.Ports) == 0 {
		t.Errorf("扫进程时应当顺便报出监听端口")
	}
}

// TestCheckRemoteProcessNoPIDNoProcess 没有 pid 文件，也没有进程在跑。
func TestCheckRemoteProcessNoPIDNoProcess(t *testing.T) {
	appDir := buildFakeTree(t)
	if err := os.Remove(filepath.Join(appDir, "application.pid")); err != nil {
		t.Fatalf("删 pid 文件失败: %v", err)
	}
	fr, err := fakeserver.Start(filepath.Dir(appDir), 0) // 0 = 没有任何 pid 算活着
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	st := CheckRemoteProcess(conn, fakeserver.RemotePath(appDir), "industry.jar")
	if st.Alive {
		t.Errorf("没有进程就不该说它活着")
	}
	if st.PID != 0 {
		t.Errorf("pid 应当是 0，实际 %d", st.PID)
	}
	if !strings.Contains(st.Note, "扫不到") {
		t.Errorf("提示不对：%q", st.Note)
	}
}

// TestRemoteLogPathEscapeAgainstFakeServer 路径穿越必须被挡住。
func TestRemoteLogPathEscapeAgainstFakeServer(t *testing.T) {
	appDir := buildFakeTree(t)
	secret := filepath.Join(filepath.Dir(appDir), "secret.log")
	mustWriteText(t, secret, "这是部署目录外面的东西\n")

	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	if _, err := ReadRemoteLogTail(conn, fakeserver.RemotePath(appDir), "../secret.log", 0); err == nil {
		t.Errorf("路径穿越必须被拒绝")
	}
}

// TestDownloadRemoteLogAgainstFakeServer 下载必须原样落盘。
//
// 「下载」是用户点名要的功能（截图里的两份日志要能直接存下来），
// 但下载这条链路之前一次都没被自动化验证过 —— 只测过「读」。
//
// 下载的语义是**逐字节复制**，不是「读出来再写」：
// GBK 日志也必须原样存成 GBK，不能被程序解成 UTF-8 再写回去
// （用户拿去看的还是服务器上那份原日志，编码一变，别的工具就认不出了）。
func TestDownloadRemoteLogAgainstFakeServer(t *testing.T) {
	appDir := buildFakeTree(t)
	// GBK 的「中文日志」：D6D0 CEC4 C8D5 D6BE
	gbkBytes := []byte{0xd6, 0xd0, 0xce, 0xc4, 0xc8, 0xd5, 0xd6, 0xbe, '\n'}
	mustWrite(t, filepath.Join(appDir, "logs", "gbk.log"), gbkBytes)

	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)
	dir := fakeserver.RemotePath(appDir)

	cases := []struct {
		relPath string
		want    []byte
	}{
		{
			relPath: "logs/industry-error.log",
			want: []byte("2026-12-07 10:00:01 ERROR 应用启动失败\n" +
				"java.lang.NullPointerException: 参数为空\n" +
				"2026-12-07 10:00:02 ERROR 重试一次\n"),
		},
		{
			relPath: "logs/industry-success.log",
			want:    []byte("2026-12-07 10:00:03 INFO 部署成功\n"),
		},
		{
			relPath: "logs/bak/industry-error.log.20241201",
			want:    []byte("2024-12-01 09:00:00 ERROR 老的错误\n"),
		},
		{
			relPath: "logs/gbk.log",
			want:    gbkBytes,
		},
	}

	for _, c := range cases {
		local := filepath.Join(t.TempDir(), filepath.Base(c.relPath))
		if err := DownloadRemoteLogTo(conn, dir, c.relPath, local); err != nil {
			t.Fatalf("下载 %s 失败: %v", c.relPath, err)
		}
		got, err := os.ReadFile(local)
		if err != nil {
			t.Fatalf("读下载下来的文件失败 %s: %v", local, err)
		}
		if !bytes.Equal(got, c.want) {
			t.Errorf("下载 %s 内容不对：\n got=%q\nwant=%q", c.relPath, got, c.want)
		}
	}
}

// TestDownloadRemoteLogRejectsEscape 下载同样不许路径穿越。
//
// 下载是「往本地写文件」，比读更危险 —— 穿越出去会把部署目录外面的文件拖下来。
//
// 注意闸门在哪一层：conn.DownloadFile 是个裸的 SFTP 原语，它不认「相对路径」这回事
// （path.Join 会把 ../secret.log 规整成 <部署目录的上一级>/secret.log，直接就能下到）。
// 真正拦住它的是 DownloadRemoteLogTo —— 校验 + 拼路径收在这一处，
// 上层只管给一个本地保存路径，不用自己记得先校验。
func TestDownloadRemoteLogRejectsEscape(t *testing.T) {
	appDir := buildFakeTree(t)
	secret := filepath.Join(filepath.Dir(appDir), "secret.log")
	mustWriteText(t, secret, "这是部署目录外面的东西\n")

	fr, err := fakeserver.Start(filepath.Dir(appDir), 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)
	dir := fakeserver.RemotePath(appDir)

	for _, bad := range []string{"../secret.log", "logs/../../secret.log", "/etc/passwd"} {
		if err := ValidateRemoteRelPath(bad); err == nil {
			t.Errorf("路径 %q 必须被拒绝", bad)
		}
	}

	// 走完整的下载入口：被拒绝的路径不该在本地留下任何文件。
	local := filepath.Join(t.TempDir(), "out.log")
	if err := DownloadRemoteLogTo(conn, dir, "../secret.log", local); err == nil {
		t.Errorf("下载穿越路径必须失败")
	}
	if _, err := os.Stat(local); err == nil {
		t.Errorf("失败的下载不该留下本地文件")
	}

	// 正常路径走同一个入口要能下下来（别把闸门写得太紧，把正常下载也挡了）。
	okLocal := filepath.Join(t.TempDir(), "ok.log")
	if err := DownloadRemoteLogTo(conn, dir, "logs/industry-error.log", okLocal); err != nil {
		t.Fatalf("正常下载失败: %v", err)
	}
	if _, err := os.Stat(okLocal); err != nil {
		t.Errorf("正常下载应该落盘: %v", err)
	}
}

func keysOf(m map[string]RemoteLogFile) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
