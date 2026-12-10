package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deploytool/internal/fakeserver"
)

// factsSample 一份格式正确的采集输出（照着远端脚本实际吐的样子写的）。
const factsSample = `###DTFACTS###
HOSTNAME=app-01
OS=Ubuntu 22.04.3 LTS
KERNEL=Linux 5.15.0-91-generic
ARCH=x86_64
CORES=8
LOAD=0.10 0.20 0.30
UPTIME=12345.67
JAVA=openjdk version "17.0.9" 2023-10-17
MEM=16384 8192 4096
DISK=102400 51200 51200 50% /
###DTPORT###
SRC=ss
INUSE=1
OWNER=users:(("java",pid=1234,fd=100))
`

func TestParseRemoteFacts(t *testing.T) {
	f := parseRemoteFacts(factsSample)

	if f.Hostname != "app-01" {
		t.Errorf("主机名 = %q", f.Hostname)
	}
	if f.OS != "Ubuntu 22.04.3 LTS" {
		t.Errorf("系统 = %q", f.OS)
	}
	if f.Cores != 8 {
		t.Errorf("核数 = %d", f.Cores)
	}
	if f.LoadAvg != "0.10 0.20 0.30" {
		t.Errorf("负载 = %q", f.LoadAvg)
	}
	if f.JavaVersion == "" {
		t.Errorf("Java 版本不该是空的")
	}
	if len(f.Notes) != 0 {
		t.Errorf("不该有提醒，实际 %v", f.Notes)
	}

	// 内存：总量 / 已用 / 可用
	if f.MemTotalMB != 16384 || f.MemUsedMB != 8192 || f.MemAvailableMB != 4096 {
		t.Errorf("内存 = %d / %d / %d", f.MemTotalMB, f.MemUsedMB, f.MemAvailableMB)
	}
	if f.MemPercent != 50 {
		t.Errorf("内存占用 = %d%%，期望 50%%", f.MemPercent)
	}

	// 磁盘
	if f.DiskTotalMB != 102400 || f.DiskUsedMB != 51200 || f.DiskFreeMB != 51200 {
		t.Errorf("磁盘 = %d / %d / %d", f.DiskTotalMB, f.DiskUsedMB, f.DiskFreeMB)
	}
	if f.DiskPercent != 50 {
		t.Errorf("磁盘占用 = %d%%，期望 50%%", f.DiskPercent)
	}
	if f.DiskMount != "/" {
		t.Errorf("挂载点 = %q", f.DiskMount)
	}
}

func TestParseRemoteFactsNotesNeverNil(t *testing.T) {
	// Notes 是给前端 .map / .length 用的 —— 永远不能是 nil。
	f := parseRemoteFacts("")
	if f.Notes == nil {
		t.Fatalf("Notes 不能是 nil（序列化成 null，前端会崩）")
	}
	if len(f.Notes) == 0 {
		t.Errorf("采集不到东西时应该给条提醒")
	}
	if f.Cores != 0 || f.MemTotalMB != 0 || f.DiskTotalMB != 0 {
		t.Errorf("采集不到就不该瞎填：%+v", f)
	}
}

func TestParseRemoteFactsNoJava(t *testing.T) {
	out := "###DTFACTS###\nHOSTNAME=h\nJAVA=\nMEM=1024 512 256\nDISK=100 50 50 50% /\n"
	f := parseRemoteFacts(out)
	if f.JavaVersion != "" {
		t.Errorf("Java 版本应是空串，实际 %q", f.JavaVersion)
	}
	// 没有 java **不再**报 note（用户 12-08 要求去掉这一行）：
	// 启动脚本里自己 export JAVA_HOME 是常态，这条提示在大多数机器上都是噪音。
	for _, n := range f.Notes {
		if strings.Contains(n, "java") {
			t.Errorf("没有 java 时不该再出提示，实际 %v", f.Notes)
		}
	}
}

func TestParseRemotePort(t *testing.T) {
	pc := parseRemotePort(factsSample, 8080)
	if !pc.InUse {
		t.Errorf("端口应当是被占用的")
	}
	if pc.Port != 8080 {
		t.Errorf("端口 = %d", pc.Port)
	}
	if pc.Source != "ss" {
		t.Errorf("判断来源 = %q", pc.Source)
	}
	if pc.Listener == "" {
		t.Errorf("占用者信息不该是空的")
	}
	if pc.Note != "" {
		t.Errorf("正常情况不该有提醒，实际 %q", pc.Note)
	}
}

func TestParseRemotePortFree(t *testing.T) {
	out := "###DTFACTS###\nHOSTNAME=h\n###DTPORT###\nSRC=ss\nINUSE=0\nOWNER=\n"
	pc := parseRemotePort(out, 9500)
	if pc.InUse {
		t.Errorf("端口不该是被占用的")
	}
	if pc.Source != "ss" {
		t.Errorf("判断来源 = %q", pc.Source)
	}
}

func TestParseRemotePortNoTools(t *testing.T) {
	out := "###DTFACTS###\nHOSTNAME=h\n###DTPORT###\nSRC=\nINUSE=0\nOWNER=\n"
	pc := parseRemotePort(out, 9500)
	if pc.InUse {
		t.Errorf("判断不了就不该说被占用")
	}
	if pc.Note == "" {
		t.Errorf("判断不了时必须说清楚（不能假装是空闲的）")
	}
}

func TestParseRemotePortNoPortRequested(t *testing.T) {
	pc := parseRemotePort("###DTFACTS###\nHOSTNAME=h\n", 0)
	if pc.InUse {
		t.Errorf("没指定端口就不该有结论")
	}
	if pc.Note == "" {
		t.Errorf("没指定端口时该说清楚")
	}
}

func TestPercentOf(t *testing.T) {
	if got := percentOf(50, 200); got != 25 {
		t.Errorf("percentOf(50,200) = %d", got)
	}
	if got := percentOf(50, 0); got != 0 {
		t.Errorf("分母为 0 时应返回 0，实际 %d", got)
	}
}

func TestParsePercent(t *testing.T) {
	if got := parsePercent("85%"); got != 85 {
		t.Errorf("parsePercent(\"85%%\") = %d", got)
	}
	if got := parsePercent(" 40 % "); got != 40 {
		t.Errorf("parsePercent(\" 40 %% \") = %d", got)
	}
	if got := parsePercent(""); got != 0 {
		t.Errorf("空串应返回 0，实际 %d", got)
	}
}

// TestCollectRemoteFactsAgainstFakeServer 走真的 SSH 链路把采集跑一遍。
func TestCollectRemoteFactsAgainstFakeServer(t *testing.T) {
	dir := t.TempDir()
	fr, err := fakeserver.Start(dir, 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	facts, pc, err := CollectRemoteFacts(context.Background(), conn, fakeserver.RemotePath(dir), 9500)
	if err != nil {
		t.Fatalf("采集失败: %v", err)
	}
	if facts.Hostname != "fake-host" {
		t.Errorf("主机名 = %q", facts.Hostname)
	}
	if facts.Cores != 4 {
		t.Errorf("核数 = %d", facts.Cores)
	}
	if facts.MemTotalMB != 8192 {
		t.Errorf("内存总量 = %d", facts.MemTotalMB)
	}
	if facts.DiskFreeMB != 30720 {
		t.Errorf("磁盘剩余 = %d", facts.DiskFreeMB)
	}
	if pc.Port != 9500 {
		t.Errorf("端口 = %d", pc.Port)
	}
	if pc.InUse {
		t.Errorf("假服务器上 9500 应当是空闲的")
	}
}

// TestArchiveRemoteJarReturnsRestorePoint 备份要报出还原点（自动回滚靠它）。
func TestArchiveRemoteJarReturnsRestorePoint(t *testing.T) {
	dir := t.TempDir()
	// 远端已经有一个 jar —— 备份的对象。
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.jar"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	fr, err := fakeserver.Start(dir, 12345)
	if err != nil {
		t.Fatalf("起假服务器失败: %v", err)
	}
	defer fr.Close()
	conn := dialFake(t, fr)

	name, err := archiveRemoteJar(context.Background(), conn, fakeserver.RemotePath(dir), "app.jar")
	if err != nil {
		t.Fatalf("备份失败: %v", err)
	}
	if name == "" {
		t.Fatalf("备份成功就该报出还原点")
	}
	if !validHistoryName(name) {
		t.Errorf("还原点名字不合法：%q", name)
	}
}
