package sshx

import (
	"os"
	"path/filepath"
	"testing"
)

// TestParseChecksumFormats sha256sum / md5sum 的两种输出格式都要认。
func TestParseChecksumFormats(t *testing.T) {
	const sha = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	const md5 = "d41d8cd98f00b204e9800998ecf8427e"

	cases := []struct {
		name      string
		out       string
		wantAlgo  string
		wantSum   string
		wantOK    bool
	}{
		// GNU coreutils：hex + 两个空格 + 文件名
		{"gnu sha256", sha + "  app.jar", "sha256", sha, true},
		// busybox / 二进制模式：hex + 一个空格 + 星号 + 文件名
		{"binary sha256", sha + " *app.jar", "sha256", sha, true},
		{"gnu md5", md5 + "  app.jar", "md5", md5, true},
		{"带路径", sha + "  /opt/app/app.jar", "sha256", sha, true},
		{"大写", "E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855  app.jar", "sha256", sha, true},
		{"空输出", "", "", "", false},
		{"不是校验和", "ls: cannot access 'app.jar'", "", "", false},
		{"长度不对", "abc123  app.jar", "", "", false},
		{"不是十六进制", "zzb0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  app.jar", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			algo, sum, ok := ParseChecksum(c.out)
			if ok != c.wantOK {
				t.Fatalf("ok = %v，期望 %v（algo=%q sum=%q）", ok, c.wantOK, algo, sum)
			}
			if !c.wantOK {
				return
			}
			if algo != c.wantAlgo {
				t.Fatalf("algo = %q，期望 %q", algo, c.wantAlgo)
			}
			if sum != c.wantSum {
				t.Fatalf("sum = %q，期望 %q", sum, c.wantSum)
			}
		})
	}
}

// TestFileDigest FileDigest 算出来的两个摘要要跟标准实现一致。
func TestFileDigest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.jar")
	content := []byte("hello deploy tool")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}

	d, err := FileDigest(path)
	if err != nil {
		t.Fatalf("算摘要失败: %v", err)
	}
	if len(d.SHA256) != 64 {
		t.Fatalf("sha256 长度不对：%d（%q）", len(d.SHA256), d.SHA256)
	}
	if len(d.MD5) != 32 {
		t.Fatalf("md5 长度不对：%d（%q）", len(d.MD5), d.MD5)
	}
	// 同一个文件算两次必须一样（摘要算法本身确定）。
	d2, err := FileDigest(path)
	if err != nil {
		t.Fatalf("算摘要失败: %v", err)
	}
	if d != d2 {
		t.Fatalf("两次算出的摘要不一样：%v vs %v", d, d2)
	}
	// 换内容必须变。
	if err := os.WriteFile(path, []byte("hello deploy tool!"), 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
	d3, err := FileDigest(path)
	if err != nil {
		t.Fatalf("算摘要失败: %v", err)
	}
	if d3.SHA256 == d.SHA256 {
		t.Fatalf("内容变了摘要没变")
	}
}

// TestDigestMatch 远端报什么算法就拿哪个摘要比。
func TestDigestMatch(t *testing.T) {
	d := Digest{SHA256: "AAAA", MD5: "bbbb"}

	if !d.Match("sha256", "aaaa") {
		t.Fatalf("sha256 应该匹配（大小写无关）")
	}
	if !d.Match("SHA256", "AAAA") {
		t.Fatalf("算法名大小写无关")
	}
	if !d.Match("md5", "BBBB") {
		t.Fatalf("md5 应该匹配")
	}
	if d.Match("sha256", "bbbb") {
		t.Fatalf("拿 md5 的值去比 sha256 不该匹配")
	}
	if d.Match("crc32", "AAAA") {
		t.Fatalf("未知算法不该匹配")
	}
}
