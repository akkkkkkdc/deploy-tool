package gitx

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// BenchmarkExportBranchLarge 量一下「把一个 300MB 的项目导到临时目录」要多久。
//
// 平时不跑（要造 300MB 的数据）：
//
//	go test -bench=ExportBranchLarge -benchtime=1x ./internal/gitx/
func BenchmarkExportBranchLarge(b *testing.B) {
	dir, git := benchRepo(b, 300<<20) // 300MB
	_ = git

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		start := time.Now()
		buildDir, cleanup, err := ExportBranch(dir, "feature")
		if err != nil {
			b.Fatalf("导出失败: %v", err)
		}
		elapsed := time.Since(start)
		size := dirSize(buildDir)
		b.ReportMetric(float64(elapsed.Microseconds())/1000, "ms/op")
		b.ReportMetric(float64(size)/(1<<20), "MiB")
		cleanup()
	}
	// 中间那个 zip 有多大（用完即删，但峰值占用要算它）
	zipSize := int64(0)
	if git != "" {
		zipPath := filepath.Join(b.TempDir(), "a.zip")
		if out, err := exec.Command(git, "-C", dir, "archive", "--format=zip", "-o", zipPath, "feature").CombinedOutput(); err == nil {
			if fi, err := os.Stat(zipPath); err == nil {
				zipSize = fi.Size()
			}
		} else {
			b.Logf("量 zip 失败: %v\n%s", err, out)
		}
	}
	b.ReportMetric(float64(zipSize)/(1<<20), "zipMiB")
}

// dirSize 目录里所有文件的总大小（字节）。
func dirSize(root string) int64 {
	var total int64
	_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total
}

// benchRepo 造一个指定总大小、两个分支的仓库，返回仓库路径。
func benchRepo(b *testing.B, totalBytes int64) (string, string) {
	b.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		b.Skip("本机没有 git")
	}
	dir := b.TempDir()

	run := func(args ...string) {
		b.Helper()
		cmd := exec.Command(git, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL="+filepath.Join(dir, "no-global-config"),
			"GIT_CONFIG_SYSTEM="+filepath.Join(dir, "no-system-config"),
			"GIT_AUTHOR_NAME=dt", "GIT_AUTHOR_EMAIL=dt@example.com",
			"GIT_COMMITTER_NAME=dt", "GIT_COMMITTER_EMAIL=dt@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
	}

	// 造数据：不可压缩的伪随机文本 + 一点二进制。
	//
	// 用可压缩的重复字符会低估 zip 的大小（实测 300MB 压到 1.6MB），
	// 那不是真实工程的样子。伪随机才接近"最坏情况"。
	chunk := make([]byte, 64*1024)
	binChunk := make([]byte, 256*1024)
	seed := uint32(12345)
	next := func() byte {
		seed = seed*1664525 + 1013904223
		return byte(seed >> 16)
	}
	for i := range chunk {
		// 限在可打印 ASCII 里，看起来像文本，但压不动
		chunk[i] = byte('!' + next()%90)
	}
	for i := range binChunk {
		binChunk[i] = next()
	}

	var written int64
	idx := 0
	for written < totalBytes {
		rel := filepath.Join("src", fmt.Sprintf("pkg%03d", idx/50), fmt.Sprintf("File%05d.java", idx))
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			b.Fatal(err)
		}
		var content []byte
		if idx%10 == 9 {
			content = binChunk
		} else {
			content = chunk
		}
		if err := os.WriteFile(p, content, 0o644); err != nil {
			b.Fatal(err)
		}
		written += int64(len(content))
		idx++
	}

	run("-c", "init.defaultBranch=main", "init")
	run("add", "-A")
	run("commit", "-m", "init")
	run("checkout", "-b", "feature")
	run("checkout", "main")

	return dir, git
}
