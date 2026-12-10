// Package sshx 封装 SSH / SFTP 连接与远程操作。
package sshx

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Conn 一条 SSH 连接（含 SFTP 通道）。
type Conn struct {
	client *ssh.Client
	sftp   *sftp.Client

	mu     sync.Mutex
	closed bool
	// done 在 Close 时关闭，keepalive 协程据此退出。
	done chan struct{}
}

// keepAliveInterval 多久发一次 keepalive。
//
// 一次部署里 SSH 通道大部分时间是空闲的（Maven 打包几分钟、探活等应用起来），
// 而防火墙 / NAT 普遍 60 秒空闲就掐连接 —— 不发 keepalive 的话，
// 「打包完准备上传」时连接早没了，报错还特别难懂。
const keepAliveInterval = 30 * time.Second

// HostKeyInfo 主机密钥信息。
type HostKeyInfo struct {
	Fingerprint string `json:"fingerprint"`
	KeyType     string `json:"keyType"`
}

// Auth 一台服务器的认证凭据。
//
// 两种方式可以同时给（比如密码 + 私钥），此时客户端会把两种都递给服务器，
// 由服务器决定先用哪个 —— 有的服务器只认一种，有的两种都开着。
type Auth struct {
	// Password 密码认证用的密码。
	Password string
	// PrivateKey 私钥正文（PEM / OpenSSH 新格式）。
	PrivateKey string
	// Passphrase 私钥口令（私钥本身带口令时才需要）。
	Passphrase string
}

// HasKey 配了私钥没有。
func (a Auth) HasKey() bool {
	return strings.TrimSpace(a.PrivateKey) != ""
}

// HasPassword 配了密码没有。
func (a Auth) HasPassword() bool {
	return strings.TrimSpace(a.Password) != ""
}

// Empty 什么凭据都没有。
func (a Auth) Empty() bool {
	return !a.HasKey() && !a.HasPassword()
}

// Dial 建立 SSH 连接。
//
// hostKeyCheck 用于 TOFU（首次使用即信任）主机密钥校验：
// 返回非 nil 错误表示拒绝该主机密钥。若连接成功且此前没有记录，
// 实际使用的指纹会通过返回值给出，调用方应将其持久化。
func Dial(host string, port int, user string, auth Auth, timeout time.Duration,
	hostKeyCheck func(fingerprint string) error) (*Conn, HostKeyInfo, error) {

	if port <= 0 {
		port = 22
	}
	if hostKeyCheck == nil {
		hostKeyCheck = func(string) error { return nil }
	}

	methods, err := authMethods(auth)
	if err != nil {
		return nil, HostKeyInfo{}, err
	}

	var seen HostKeyInfo

	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            methods,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			seen = HostKeyInfo{Fingerprint: fp, KeyType: key.Type()}
			return hostKeyCheck(fp)
		},
		Timeout: timeout,
	}

	addr := net.JoinHostPort(host, fmt.Sprint(port))
	client, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		return nil, HostKeyInfo{}, classifyDialError(err, host, port)
	}

	conn := &Conn{client: client, done: make(chan struct{})}
	sftpClient, err := sftp.NewClient(client)
	if err != nil {
		client.Close()
		close(conn.done)
		return nil, HostKeyInfo{}, fmt.Errorf("打开 SFTP 通道失败: %w", err)
	}
	conn.sftp = sftpClient
	conn.startKeepAlive(keepAliveInterval)
	return conn, seen, nil
}

// authMethods 把 Auth 变成 SSH 客户端能用的认证方式列表。
func authMethods(a Auth) ([]ssh.AuthMethod, error) {
	var out []ssh.AuthMethod

	if a.HasKey() {
		signer, err := ParsePrivateKey(a.PrivateKey, a.Passphrase)
		if err != nil {
			return nil, err
		}
		out = append(out, ssh.PublicKeys(signer))
	}

	if a.HasPassword() {
		password := a.Password
		out = append(out, ssh.Password(password))
		// 部分服务器只允许 keyboard-interactive 交互式密码认证
		out = append(out, ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				answers[i] = password
			}
			return answers, nil
		}))
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("没有可用的 SSH 认证方式：请在「编辑服务器」里填写密码或私钥")
	}
	return out, nil
}

// startKeepAlive 定期向服务器发 keepalive 请求，保住长时间空闲的连接。
//
// 失败不处理：连接真断了的话，后续的读写操作自己会报错，
// 这里没必要提前把连接标记成不可用。
func (c *Conn) startKeepAlive(interval time.Duration) {
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-c.done:
				return
			case <-t.C:
				c.mu.Lock()
				closed := c.closed
				c.mu.Unlock()
				if closed {
					return
				}
				// wantReply=true：服务器不在线时这里会返回错误，
				// 但我们不据此断开 —— 让真正的业务操作去暴露问题。
				_, _, _ = c.client.SendRequest("keepalive@openssh.com", true, nil)
			}
		}
	}()
}

// classifyDialError 把底层错误翻译成用户能看懂的提示。
func classifyDialError(err error, host string, port int) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unable to authenticate") || strings.Contains(msg, "no supported methods"):
		return fmt.Errorf("SSH 认证失败：用户名或密码错误（服务器 %s:%d）", host, port)
	case strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "context deadline exceeded"):
		return fmt.Errorf("SSH 连接超时：服务器 %s:%d 无响应，请检查服务器状态、防火墙与端口", host, port)
	case strings.Contains(msg, "connection refused"):
		return fmt.Errorf("SSH 连接被拒绝：%s:%d 未开放 SSH 服务", host, port)
	case strings.Contains(msg, "no such host"):
		return fmt.Errorf("无法解析主机名：%s", host)
	case strings.Contains(msg, "host key") || strings.Contains(msg, "mismatch"):
		return err
	default:
		return fmt.Errorf("SSH 连接失败：%s:%d — %w", host, port, err)
	}
}

// Close 关闭连接。
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	// 停掉 keepalive 协程。
	if c.done != nil {
		close(c.done)
	}
	if c.sftp != nil {
		_ = c.sftp.Close()
	}
	if c.client != nil {
		return c.client.Close()
	}
	return nil
}

// Upload 上传本地文件到远程路径，并回调进度。
//
// **先写临时文件再原子替换目标**，不直接往目标路径写：
// 传到一半失败（网络抖、进程被取消）时，直接写会在远端留下一个
// 半截的 jar —— 下次启动脚本可能就跑这个坏包，而且没有任何报错。
func (c *Conn) Upload(localPath, remotePath string, progress func(sent, total int64)) error {
	_, err := c.UploadWithDigest(localPath, remotePath, progress)
	return err
}

// UploadWithDigest 上传本地文件到远程路径，并**顺便**算出本地文件的校验和。
//
// 摘要在读取时顺手算，不额外再读一遍文件（jar 动辄几十上百 MB，
// 多读一遍很慢）。
//
// 返回的摘要用来跟远端算出来的校验和比对 —— 只比大小发现不了
// "大小一样但内容被截断/损坏"的情况。
func (c *Conn) UploadWithDigest(localPath, remotePath string, progress func(sent, total int64)) (Digest, error) {
	local, err := os.Open(localPath)
	if err != nil {
		return Digest{}, fmt.Errorf("打开本地文件失败: %w", err)
	}
	defer local.Close()

	info, err := local.Stat()
	if err != nil {
		return Digest{}, fmt.Errorf("读取本地文件信息失败: %w", err)
	}
	total := info.Size()

	tmpPath := remotePath + ".dt-tmp"
	remote, err := c.sftp.Create(tmpPath)
	if err != nil {
		return Digest{}, fmt.Errorf("创建远程文件失败 (%s): %w", tmpPath, err)
	}
	// 失败路径上把半截临时文件清掉，别在远端攒垃圾。
	cleanupTmp := func() { _ = c.sftp.Remove(tmpPath) }

	sha := sha256.New()
	md := md5.New()
	var written int64
	buf := make([]byte, 256*1024)
	for {
		n, rerr := local.Read(buf)
		if n > 0 {
			sha.Write(buf[:n])
			md.Write(buf[:n])
			w, werr := remote.Write(buf[:n])
			written += int64(w)
			if progress != nil {
				progress(written, total)
			}
			if werr != nil {
				_ = remote.Close()
				cleanupTmp()
				return Digest{}, fmt.Errorf("写入远程文件失败: %w", werr)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = remote.Close()
			cleanupTmp()
			return Digest{}, fmt.Errorf("读取本地文件失败: %w", rerr)
		}
	}
	// 必须先 Close 再 rename：SFTP 的写入在 Close 时才真正落盘。
	if err := remote.Close(); err != nil {
		cleanupTmp()
		return Digest{}, fmt.Errorf("关闭远程文件失败: %w", err)
	}

	// 原子替换。个别 SFTP 服务端不允许 rename 覆盖已存在的目标
	// （用的是 link+unlink 而不是 rename(2)），那就退一步：先删再改名。
	if err := c.sftp.Rename(tmpPath, remotePath); err != nil {
		_ = c.sftp.Remove(remotePath)
		if err2 := c.sftp.Rename(tmpPath, remotePath); err2 != nil {
			cleanupTmp()
			return Digest{}, fmt.Errorf("替换远程文件失败 (%s → %s): %v（重试: %w）",
				tmpPath, remotePath, err, err2)
		}
	}
	return Digest{
		SHA256: hex.EncodeToString(sha.Sum(nil)),
		MD5:    hex.EncodeToString(md.Sum(nil)),
	}, nil
}

// WriteFile 写一个小的文本文件到远程。
func (c *Conn) WriteFile(remotePath, content string) error {
	f, err := c.sftp.Create(remotePath)
	if err != nil {
		return fmt.Errorf("创建远程文件失败 (%s): %w", remotePath, err)
	}
	defer f.Close()
	if _, err := f.Write([]byte(content)); err != nil {
		return fmt.Errorf("写入远程文件失败: %w", err)
	}
	return nil
}

// RemoveFile 删掉一个远端文件。
//
// 走 SFTP 而不是远端 shell —— 删一个文件而已，
// 没必要在服务器上起一个 rm 进程。
// 文件不存在时不算错（调用方大多只是想「确保它没了」）。
func (c *Conn) RemoveFile(remotePath string) error {
	if err := c.sftp.Remove(remotePath); err != nil {
		if _, statErr := c.sftp.Stat(remotePath); statErr != nil {
			return nil
		}
		return fmt.Errorf("删除远程文件失败 (%s): %w", remotePath, err)
	}
	return nil
}

// ExecCapture 执行一条命令并返回标准输出。
//
// 不带 ctx、没有超时 —— 只给「后台跑、不需要被取消」的地方用。
// 部署链路上的命令一律走 ExecCaptureCtx。
func (c *Conn) ExecCapture(cmd string) (string, error) {
	return c.ExecCaptureCtx(context.Background(), cmd, 0)
}

// ExecCaptureCtx 执行一条命令并返回标准输出。
//
// ctx 取消或超过 timeout 时立刻中断远端会话（不等远端自己结束）。
//
// 为什么要有它：以前所有远端调用都没有 ctx 也没有超时 ——
// 远端命令卡住（网络半开、脚本前台不返回）时，界面上点「取消」没反应，
// 只能等 TCP 层自己超时，可能好几分钟。
//
// timeout 传 0 表示不设墙钟超时（只受 ctx 控制）。
func (c *Conn) ExecCaptureCtx(ctx context.Context, cmd string, timeout time.Duration) (string, error) {
	session, err := c.client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()
	var out, errBuf bytes.Buffer
	session.Stdout = &out
	session.Stderr = &errBuf
	if err := runSession(ctx, session, cmd, timeout); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg != "" {
			return out.String(), fmt.Errorf("%s（%s）", err, msg)
		}
		return out.String(), err
	}
	return out.String(), nil
}

// RunStream 执行命令并实时回调每一行输出。
func (c *Conn) RunStream(cmd string, onLine func(string)) error {
	return c.RunStreamCtx(context.Background(), cmd, onLine, 0)
}

// RunStreamCtx 执行命令并实时回调每一行输出。
//
// ctx 取消或超过 timeout 时立刻中断远端会话。
// timeout 传 0 表示不设墙钟超时（只受 ctx 控制）—— 用户的启动脚本可能要跑很久。
func (c *Conn) RunStreamCtx(ctx context.Context, cmd string, onLine func(string), timeout time.Duration) error {
	session, err := c.client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()

	lw := &lineWriter{onLine: onLine}
	session.Stdout = lw
	session.Stderr = lw
	err = runSession(ctx, session, cmd, timeout)
	// 远端最后一段输出可能没有换行符 —— 不 Flush 的话那一行会被静默丢掉。
	lw.Flush()
	return err
}

// runSession 跑一条远端命令，并在 ctx 取消 / 超时时把会话打断。
//
// 用 Start + Wait（而不是 Run）才能在命令还在跑的时候把会话关掉：
// Run 会一直等到命令自己结束。
func runSession(ctx context.Context, session *ssh.Session, cmd string, timeout time.Duration) error {
	if err := session.Start(cmd); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()

	var timeoutC <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		timeoutC = t.C
	}

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// 先要个终止信号，再关通道 —— 两者都做，SIGKILL 对忽略软信号的程序也管用。
		_ = session.Signal(ssh.SIGKILL)
		_ = session.Close()
		<-done
		return fmt.Errorf("远端命令已取消: %w", ctx.Err())
	case <-timeoutC:
		_ = session.Close()
		<-done
		return fmt.Errorf("远端命令超时（%s）", timeout)
	}
}

// lineWriter 把任意切分的字节流还原成行。
type lineWriter struct {
	mu     sync.Mutex
	buf    []byte
	onLine func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		w.buf = w.buf[i+1:]
		if w.onLine != nil {
			w.onLine(line)
		}
	}
	// 远端一直没吐换行符（把二进制内容当日志输出）时，缓冲会一直涨 ——
	// 内存被吃光。超过上限就丢掉前面的，只留最后一段。
	if len(w.buf) > maxLineBytes {
		w.buf = w.buf[len(w.buf)-maxLineBytes:]
	}
	return len(p), nil
}

// maxLineBytes 单行缓冲上限（1 MB）。
//
// 正常的启动脚本输出每行都是几十字节；1 MB 一行意味着远端在吐二进制内容。
const maxLineBytes = 1 << 20

// Flush 输出缓冲区中剩余的半行。
func (w *lineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 && w.onLine != nil {
		w.onLine(strings.TrimRight(string(w.buf), "\r"))
	}
	w.buf = nil
}
