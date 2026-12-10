package deploy

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestTempOwnerPid 目录名里的进程号要能正确抠出来。
func TestTempOwnerPid(t *testing.T) {
	cases := []struct {
		name string
		want int
		ok   bool
	}{
		{"dtw-12345-987654321", 12345, true},
		{"dtb-999-abc", 999, true},
		{"dtw-", 0, false},
		{"dtw-noPID", 0, false},
		{"dtw--5", 0, false},
		{"dtw-abc-def", 0, false},
		{"别的目录-123-x", 0, false},
	}
	for _, c := range cases {
		pid, ok := tempOwnerPid(c.name)
		if ok != c.ok || (ok && pid != c.want) {
			t.Errorf("%q -> (%d, %v)，期望 (%d, %v)", c.name, pid, ok, c.want, c.ok)
		}
	}
}

// TestSweepTempDirs 主人进程死了的目录要删掉，还活着的必须留着。
//
// 这一条直接关系到「%TEMP% 越攒越多」那个问题：
// 误删了正在用的目录，正在打包的那次部署就崩了。
func TestSweepTempDirs(t *testing.T) {
	root := t.TempDir()

	// 主人进程肯定不在了（这个进程号不会有人用）。
	deadDir := filepath.Join(root, fmt.Sprintf("%s999999999-orphan", tempPrefixWorkCopy))
	if err := os.MkdirAll(deadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deadDir, "x"), []byte("垃圾"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 分支副本那种前缀也要清。
	deadBranch := filepath.Join(root, fmt.Sprintf("%s999999998-orphan", tempPrefixBranch))
	if err := os.MkdirAll(deadBranch, 0o755); err != nil {
		t.Fatal(err)
	}

	// 主人就是当前进程 —— 正在用，不能删。
	liveDir := filepath.Join(root, fmt.Sprintf("%s%d-inuse", tempPrefixWorkCopy, os.Getpid()))
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 跟临时目录无关的目录，更不能删。
	otherDir := filepath.Join(root, "not-ours")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}

	removed := sweepTempDirs(root)

	if _, err := os.Stat(deadDir); err == nil {
		t.Errorf("主人进程已经没了的目录应当被删掉")
	}
	if _, err := os.Stat(deadBranch); err == nil {
		t.Errorf("分支副本那种孤儿目录也应当被删掉")
	}
	if _, err := os.Stat(liveDir); err != nil {
		t.Errorf("正在用的目录不能删: %v", err)
	}
	if _, err := os.Stat(otherDir); err != nil {
		t.Errorf("无关的目录不能删: %v", err)
	}
	if len(removed) != 2 {
		t.Errorf("应当正好删掉 2 个目录，实际 %d（%v）", len(removed), removed)
	}
}
