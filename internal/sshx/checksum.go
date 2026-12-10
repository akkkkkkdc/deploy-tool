package sshx

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Digest 一个文件的校验和。
//
// 两种都算：远端不一定装 sha256sum（精简过的容器镜像常常只有 md5sum，
// 甚至两个都没有），两个都带着才能在远端有哪个就比哪个。
type Digest struct {
	// SHA256 64 位十六进制。
	SHA256 string
	// MD5 32 位十六进制。
	MD5 string
}

// Stat 读远端文件的信息（大小、修改时间等）。
//
// 用 SFTP 的 stat 而不是 `ls -lh`：
//   - 不用在远端起一个 ls 进程，少一次往返
//   - 拿到的是精确字节数，不是给人看的 "-rw-r--r-- 1 root root 12M Aug 7 10:00"
func (c *Conn) Stat(remotePath string) (os.FileInfo, error) {
	fi, err := c.sftp.Stat(remotePath)
	if err != nil {
		return nil, fmt.Errorf("读取远程文件信息失败 (%s): %w", remotePath, err)
	}
	return fi, nil
}

// RemoteChecksum 算远端文件的校验和。
//
// 优先 sha256sum，没有就 md5sum，再没有就报错 —— 由调用方降级成只比大小。
// 返回的 algo 是 "sha256" 或 "md5"。
func (c *Conn) RemoteChecksum(remotePath string) (algo, sum string, err error) {
	return c.RemoteChecksumCtx(context.Background(), remotePath, 0)
}

// RemoteChecksumCtx 算远端文件的校验和，可被 ctx 取消。
//
// timeout 传 0 表示不设墙钟超时。
func (c *Conn) RemoteChecksumCtx(ctx context.Context, remotePath string, timeout time.Duration) (algo, sum string, err error) {
	quoted := shQuote(remotePath)
	for _, tool := range []struct {
		algo string
		cmd  string
	}{
		{"sha256", "sha256sum"},
		{"md5", "md5sum"},
	} {
		out, err := c.ExecCaptureCtx(ctx, tool.cmd+" "+quoted, timeout)
		if err != nil {
			// 命令不存在（很多精简镜像两个都没有）→ 试下一个。
			continue
		}
		if gotAlgo, gotSum, ok := ParseChecksum(out); ok {
			return gotAlgo, gotSum, nil
		}
	}
	return "", "", errors.New("远端没有 sha256sum / md5sum，无法计算校验和")
}

// ParseChecksum 解析 sha256sum / md5sum 的输出。
//
// 输出有两种常见格式（GNU coreutils 与 busybox 的差别）：
//
//	<hex>  <文件名>      两个空格
//	<hex> *<文件名>      二进制模式，一个空格加星号
//
// 算法按十六进制长度判断：64 位是 sha256，32 位是 md5。
func ParseChecksum(out string) (algo, sum string, ok bool) {
	fields := strings.Fields(strings.TrimSpace(out))
	if len(fields) == 0 {
		return "", "", false
	}
	hexSum := strings.ToLower(fields[0])
	if len(hexSum) != 64 && len(hexSum) != 32 {
		return "", "", false
	}
	for _, c := range hexSum {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", "", false
		}
	}
	if len(hexSum) == 64 {
		return "sha256", hexSum, true
	}
	return "md5", hexSum, true
}

// FileDigest 算本地文件的校验和（sha256 + md5）。
func FileDigest(path string) (Digest, error) {
	f, err := os.Open(path)
	if err != nil {
		return Digest{}, err
	}
	defer f.Close()
	sha := sha256.New()
	md := md5.New()
	if _, err := io.Copy(io.MultiWriter(sha, md), f); err != nil {
		return Digest{}, err
	}
	return Digest{
		SHA256: hex.EncodeToString(sha.Sum(nil)),
		MD5:    hex.EncodeToString(md.Sum(nil)),
	}, nil
}

// Match 判断远端算出来的校验和跟本地的是不是同一个文件。
func (d Digest) Match(algo, sum string) bool {
	switch strings.ToLower(algo) {
	case "sha256":
		return strings.EqualFold(d.SHA256, sum)
	case "md5":
		return strings.EqualFold(d.MD5, sum)
	}
	return false
}

// shQuote 用单引号包裹 shell 参数。
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
