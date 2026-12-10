package deploy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deploytool/internal/fakeserver"
)

// TestCheckRemoteProcessPortsNeverNil Ports 永远不能是 nil。
//
// nil 切片序列化成 JSON 的 null，前端 st.ports.length 直接抛异常 ——
// 整个界面白掉（真机核对时真的白过一次）。
// 这条测试专门盯住「走 pid 文件那条路」—— 那条路本来不扫进程，Ports 天然是零值。
func TestCheckRemoteProcessPortsNeverNil(t *testing.T) {
	appDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(appDir, "application.pid"), []byte("12345\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fr, err := fakeserver.Start(appDir, 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	st := CheckRemoteProcess(conn, fakeserver.RemotePath(appDir), "app.jar")
	if st.Ports == nil {
		t.Fatal("Ports 不能是 nil（序列化成 null，前端会崩）")
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"ports":[]`) {
		t.Errorf("Ports 应当序列化成空数组，实际：%s", b)
	}
}

// TestListRemoteJarVersionsEmptyIsNotNil 没有历史版本时返回空切片，不能是 nil。
//
// 理由同上：nil → JSON null → 前端 versions.length 抛异常，
// 「还没有可回滚的版本」这句友好提示根本弹不出来。
func TestListRemoteJarVersionsEmptyIsNotNil(t *testing.T) {
	dir := t.TempDir()
	fr, err := fakeserver.Start(dir, 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	vs, err := ListRemoteJarVersions(conn, fakeserver.RemotePath(dir), "app.jar")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if vs == nil {
		t.Fatal("没有历史版本时必须返回空切片，不能是 nil")
	}
	b, err := json.Marshal(vs)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "[]" {
		t.Errorf("应当序列化成空数组，实际：%s", b)
	}
}

// TestParseLivenessOutput 解析进程扫描脚本的输出。
//
// 这一层是纯函数 —— 远端脚本的输出格式先在这里钉住，
// 免得改了 shell 却没人发现解析悄悄错了。
func TestParseLivenessOutput(t *testing.T) {
	cases := []struct {
		name      string
		out       string
		wantPID   int
		wantPorts []int
	}{
		{
			name: "正常：有 pid 有端口",
			out:  "__DT_PID__ 4242\n__DT_PORTS__ 9500 8080\n",
			// 端口按出现顺序保留（脚本那边已经 sort -u 过）。
			wantPID:   4242,
			wantPorts: []int{9500, 8080},
		},
		{
			name: "没有进程",
			out:  "__DT_PID__ \n__DT_PORTS__ \n",
		},
		{
			name:    "输出为空（命令没跑成）",
			out:     "",
			wantPID: 0,
		},
		{
			name: "pid 不是数字",
			out:  "__DT_PID__ abc\n__DT_PORTS__\n",
		},
		{
			name: "端口里有垃圾",
			out:  "__DT_PID__ 7\n__DT_PORTS__ 80 abc 65536\n",
			// 65536 越界，丢掉；abc 不是数字，丢掉。
			wantPID:   7,
			wantPorts: []int{80},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pid, ports := parseLivenessOutput(c.out)
			if pid != c.wantPID {
				t.Errorf("pid = %d，期望 %d", pid, c.wantPID)
			}
			if len(ports) != len(c.wantPorts) {
				t.Fatalf("端口 = %v，期望 %v", ports, c.wantPorts)
			}
			for i := range ports {
				if ports[i] != c.wantPorts[i] {
					t.Fatalf("端口 = %v，期望 %v", ports, c.wantPorts)
				}
			}
		})
	}
}

// TestCurrentVersionMarkerRoundTrip 「当前跑的是哪一版」的标记要能写能读。
//
// 这个标记是「回滚到上一版」能连着退两格的关键：
// 没有它，第二次点回滚还是回到同一个文件。
func TestCurrentVersionMarkerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(dir, jarHistoryDir)
	if err := os.MkdirAll(hist, 0o755); err != nil {
		t.Fatal(err)
	}
	fr, err := fakeserver.Start(dir, 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)
	remoteDir := fakeserver.RemotePath(dir)

	if got := currentVersionFile(conn, remoteDir); got != "" {
		t.Errorf("一开始不该有标记，实际 %q", got)
	}
	if err := markCurrentVersion(conn, remoteDir, "app.jar.1700000000"); err != nil {
		t.Fatalf("写标记失败: %v", err)
	}
	if got := currentVersionFile(conn, remoteDir); got != "app.jar.1700000000" {
		t.Errorf("标记读回来不对：%q", got)
	}
	// 标记文件不该被历史版本的 glob 扫到（它不叫 <jar 名>.*）。
	if strings.Contains(jarHistoryCurrent, " ") {
		t.Errorf("标记文件名 %q 不该带空格", jarHistoryCurrent)
	}
}

// TestArchiveRemoteJarSkipsWhenAlreadyInHistory 当前这一版已经在历史里时，
// 不该再备一份 —— 否则历史里会出现两个一模一样的文件，
// 版本列表看着像乱了。
func TestArchiveRemoteJarSkipsWhenAlreadyInHistory(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(dir, jarHistoryDir)
	if err := os.MkdirAll(hist, 0o755); err != nil {
		t.Fatal(err)
	}
	ver := "app.jar.1700000000"
	if err := os.WriteFile(filepath.Join(hist, ver), []byte("旧 jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hist, jarHistoryCurrent), []byte(ver), 0o644); err != nil {
		t.Fatal(err)
	}
	fr, err := fakeserver.Start(dir, 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	// 还原点应该是当前跑着的那一版（它已经在历史里了）。
	restore, err := archiveRemoteJar(context.Background(), conn, fakeserver.RemotePath(dir), "app.jar")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if restore != ver {
		t.Errorf("还原点应当是当前这一版 %q，实际 %q", ver, restore)
	}
	for _, cmd := range fr.Executed() {
		if strings.Contains(cmd, "cp -p") {
			t.Errorf("当前这一版已经在历史里，不该再拷一份：%q", cmd)
		}
	}
	// 备过了就把标记清掉 —— 新的 jar 装上去之后，当前这一版不再是历史版本。
	if got := currentVersionFile(conn, fakeserver.RemotePath(dir)); got != "" {
		t.Errorf("标记应当被清掉，实际 %q", got)
	}
}
