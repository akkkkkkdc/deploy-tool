package deploy

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNormalizeRemoteDir 远端目录的规整规则。
//
// 关键：探活脚本和快照脚本必须算出**一模一样**的绝对路径，
// 否则偏移量对不上，日志就读不出来。
func TestNormalizeRemoteDir(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"/opt/demo/app-a", "/opt/demo/app-a"},
		{"/opt/demo/app-a/", "/opt/demo/app-a"},
		{"C:\\app\\logs", "C:/app/logs"},
		{"", "."},
		{"   ", "."},
		{".", "."},
		{"/", "/"},
	}
	for _, c := range cases {
		if got := normalizeRemoteDir(c.in); got != c.want {
			t.Fatalf("normalizeRemoteDir(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestRemoteAbsPath 绝对路径的拼法。
//
// 不能用 path.Join —— 它会把 "./x" 规整成 "x"，
// 跟远端脚本里的字符串拼接对不上。
func TestRemoteAbsPath(t *testing.T) {
	cases := []struct {
		dir  string
		rel  string
		want string
	}{
		{"/opt/demo/app-a", "logs/app.log", "/opt/demo/app-a/logs/app.log"},
		{".", "logs/app.log", "./logs/app.log"},
		{"/opt/demo/app-a", "/var/log/app.log", "/var/log/app.log"},
		{"/opt/demo/app-a", "", "/opt/demo/app-a"},
	}
	for _, c := range cases {
		if got := remoteAbsPath(c.dir, c.rel); got != c.want {
			t.Fatalf("remoteAbsPath(%q, %q) = %q，期望 %q", c.dir, c.rel, got, c.want)
		}
	}
}

// TestLogSnapshotShell 快照序列化成 shell 能读的两列文本。
func TestLogSnapshotShell(t *testing.T) {
	snap := LogSnapshot{
		Files: map[string]int64{
			"/b/logs/app.log": 100,
			"/a/app.log":      20,
		},
		StartUnix: 1765000000,
	}
	got := snap.shell()
	want := "/a/app.log|20\n/b/logs/app.log|100\n"
	if got != want {
		t.Fatalf("快照序列化错误:\n实际 %q\n期望 %q", got, want)
	}
	if snap.sizeOf("/b/logs/app.log") != 100 {
		t.Fatalf("sizeOf 取错了大小")
	}
	if snap.sizeOf("/不存在的文件") != 0 {
		t.Fatalf("不在快照里的文件大小应当是 0")
	}
	if (LogSnapshot{}).shell() != "" {
		t.Fatalf("空快照应当序列化成空串")
	}
}

// TestDumpProbeCommand 把探活命令导出到文件，供真机（Git Bash）实跑脚本用。
//
// 只在设置 DTPROBE_DUMP 环境变量时才有输出，平时直接跳过。
func TestDumpProbeCommand(t *testing.T) {
	out := os.Getenv("DTPROBE_DUMP")
	if out == "" {
		t.Skip("未设置 DTPROBE_DUMP，跳过")
	}
	dir := os.Getenv("DTPROBE_DIR")
	snap := LogSnapshot{Files: map[string]int64{}}
	if v := os.Getenv("DTPROBE_START"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			snap.StartUnix = n
		}
	} else {
		snap.StartUnix = 1765000000
	}
	if p := os.Getenv("DTPROBE_SNAP"); p != "" {
		// 快照单独给一份：路径|大小，每行一条。
		for _, line := range strings.Split(p, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "|", 2)
			if len(parts) != 2 {
				continue
			}
			n, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
			if err != nil {
				continue
			}
			snap.Files[parts[0]] = n
		}
	}
	cmd := probeCommand(ProbeOptions{
		Dir:     dir,
		JarName: "industry-0.0.1-SNAPSHOT.jar",
		Port:    9500,
		LogSnap: snap,
	})
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, []byte(cmd), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("已导出探活命令到 %s", out)

	// 快照脚本一并导出，方便在本地 bash 里跑「快照 → 改文件 → 探活」的全流程。
	if snapOut := os.Getenv("DTPROBE_DUMP_SNAP"); snapOut != "" {
		script := "cd " + shQuote(normalizeRemoteDir(dir)) + " && " + snapshotScript(normalizeRemoteDir(dir), "")
		if err := os.MkdirAll(filepath.Dir(snapOut), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(snapOut, []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("已导出快照命令到 %s", snapOut)
	}
}
