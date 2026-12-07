package sshx

import (
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"
)

// RemoteEntry 远端目录里的一个条目。
type RemoteEntry struct {
	// Name 条目名（不含目录）。
	Name string
	// IsDir 是不是目录。
	IsDir bool
	// Size 字节数（目录为 0）。
	Size int64
	// ModTime 修改时间。
	ModTime time.Time
}

// ListDir 列出远端目录下的条目。
//
// 用 SFTP 的 ReadDir 而不是 `ls -l`：不用在远端起进程，
// 也不会因为各家 ls 的输出格式不同而解析失败。
func (c *Conn) ListDir(remotePath string) ([]RemoteEntry, error) {
	infos, err := c.sftp.ReadDir(remotePath)
	if err != nil {
		return nil, fmt.Errorf("读取远程目录失败 (%s): %w", remotePath, err)
	}
	out := make([]RemoteEntry, 0, len(infos))
	for _, fi := range infos {
		out = append(out, RemoteEntry{
			Name:    fi.Name(),
			IsDir:   fi.IsDir(),
			Size:    fi.Size(),
			ModTime: fi.ModTime(),
		})
	}
	return out, nil
}

// ReadFile 读远端文件的内容，最多读 maxBytes 字节（0 = 不限制）。
//
// maxBytes 是硬上限：远端日志动辄几十上百 MB，
// 一次全拉回来既慢又可能把界面卡死。
func (c *Conn) ReadFile(remotePath string, maxBytes int64) ([]byte, error) {
	f, err := c.sftp.Open(remotePath)
	if err != nil {
		return nil, fmt.Errorf("打开远程文件失败 (%s): %w", remotePath, err)
	}
	defer f.Close()

	var r io.Reader = f
	if maxBytes > 0 {
		r = io.LimitReader(f, maxBytes)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("读取远程文件失败 (%s): %w", remotePath, err)
	}
	return data, nil
}

// ReadFileTail 读远端文件**末尾**最多 maxBytes 字节。
//
// 先 stat 拿到大小，再从末尾往前读 —— 不用把整个文件传回来。
//
// cutHead 表示返回的数据是不是从文件中间开始的：
// 从中间开始时第一行多半是被切断的（半个字符），调用方要自己处理。
func (c *Conn) ReadFileTail(remotePath string, maxBytes int64) (data []byte, totalSize int64, cutHead bool, err error) {
	fi, err := c.sftp.Stat(remotePath)
	if err != nil {
		return nil, 0, false, fmt.Errorf("读取远程文件信息失败 (%s): %w", remotePath, err)
	}
	totalSize = fi.Size()
	if maxBytes <= 0 || totalSize <= maxBytes {
		data, err = c.ReadFile(remotePath, 0)
		return data, totalSize, false, err
	}

	f, err := c.sftp.Open(remotePath)
	if err != nil {
		return nil, totalSize, false, fmt.Errorf("打开远程文件失败 (%s): %w", remotePath, err)
	}
	defer f.Close()

	if _, err := f.Seek(totalSize-maxBytes, io.SeekStart); err != nil {
		// 有些 SFTP 服务端不支持 seek，退回从开头限流读。
		// 这时拿到的是**文件头**，不是尾部 —— cutHead 必须是 false，
		// 否则调用方会把本来完整的第一行当成半截丢掉。
		data, rerr := c.ReadFile(remotePath, maxBytes)
		return data, totalSize, false, rerr
	}
	data, err = io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, totalSize, false, fmt.Errorf("读取远程文件失败 (%s): %w", remotePath, err)
	}
	return data, totalSize, true, nil
}

// DownloadFile 把远端文件下载到本地路径（本地文件会被覆盖）。
func (c *Conn) DownloadFile(remotePath, localPath string) error {
	rf, err := c.sftp.Open(remotePath)
	if err != nil {
		return fmt.Errorf("打开远程文件失败 (%s): %w", remotePath, err)
	}
	defer rf.Close()

	lf, err := os.Create(localPath)
	if err != nil {
		return fmt.Errorf("创建本地文件失败 (%s): %w", localPath, err)
	}
	defer lf.Close()

	if _, err := io.Copy(lf, rf); err != nil {
		return fmt.Errorf("下载远程文件失败 (%s → %s): %w", remotePath, localPath, err)
	}
	return nil
}

// JoinRemote 拼远端路径（统一用 /）。
func JoinRemote(dir, name string) string {
	dir = strings.TrimRight(strings.TrimSpace(dir), "/")
	name = strings.TrimSpace(name)
	if dir == "" {
		return name
	}
	return path.Join(dir, name)
}
