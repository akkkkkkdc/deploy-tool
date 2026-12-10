// Package fakeserver 提供一台进程内的假 SSH 服务器。
//
// 用途：把「远端」这件事在本地跑起来 ——
//   - 单元测试里验证远端日志 / 进程状态这些要真的走 SSH + SFTP 的路径；
//   - 界面核对时起一台真的能连的假服务器，让「远端日志」弹窗显示真实内容。
//
// 它只做两件事：
//  1. SFTP 子系统：把远端路径映射到本地目录（Windows 上写成 "/C:/Users/..."）。
//  2. exec：只认 `kill -0 <pid>` 这条命令（工具用它判进程死活）。
//
// 绝不能拿去连真实的服务器 —— 它不做任何鉴权之外的安全检查，
// 存在的意义就是给测试用。
package fakeserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// killRE 只匹配工具真正用到的那条命令。
var killRE = regexp.MustCompile(`kill -0 (\d+)`)

// livenessMarker 进程扫描脚本的输出标记。
//
// 真的服务器上这条命令要扫 /proc 和 ps；假服务器不会跑 shell，
// 所以这里认出标记，直接把「活着的那个 pid」吐回去 ——
// 这样「进程存活」那套逻辑在测试里也能真的跑通。
const livenessMarker = "__DT_PID__"

// factsMarker 远端实况采集脚本的输出标记。
const factsMarker = "###DTFACTS###"

// histNameRE 从备份脚本里抠出 jar 的文件名。
//
// 备份脚本长这样：
//
//	_name='app.jar'."$(date +%s)"
//
// 假服务器不会真的 cp，所以这里从脚本里把名字抠出来，
// 按"备份成功了"回一个文件名 —— 自动回滚才有还原点可用。
var histNameRE = regexp.MustCompile(`_name='([^']+)'`)

// Server 一台假的远端服务器。
type Server struct {
	listener net.Listener
	// alivePID 哪些 pid 算活着（其余的当作已经退出）。
	alivePID int
	// mu 保护 execLog。
	mu      sync.Mutex
	execLog []string
}

// Start 起一台假服务器，root 是它在本地文件系统上的根目录。
//
// alivePID 是「进程还活着」的 pid（0 = 没有任何 pid 算活着）。
func Start(root string, alivePID int) (*Server, error) {
	// 主机密钥现场生成 —— 不依赖任何固定密钥。
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成测试密钥失败: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("生成 SSH 签名器失败: %w", err)
	}

	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "deployer" && string(pass) == "s3cret" {
				return nil, nil
			}
			return nil, fmt.Errorf("用户名或密码不对")
		},
	}
	config.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("监听失败: %w", err)
	}

	s := &Server{listener: ln, alivePID: alivePID}
	go s.acceptLoop(config)
	return s, nil
}

// Addr 返回监听地址（形如 127.0.0.1:34567）。
func (s *Server) Addr() string {
	return s.listener.Addr().String()
}

// Port 返回监听端口。
func (s *Server) Port() int {
	if a, ok := s.listener.Addr().(*net.TCPAddr); ok {
		return a.Port
	}
	return 0
}

// Close 停掉服务器。
func (s *Server) Close() error {
	return s.listener.Close()
}

// Executed 返回跑过的 exec 命令。
func (s *Server) Executed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.execLog...)
}

func (s *Server) acceptLoop(config *ssh.ServerConfig) {
	for {
		c, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handleConn(c, config)
	}
}

func (s *Server) handleConn(nc net.Conn, config *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(nc, config)
	if err != nil {
		return
	}
	defer sconn.Close()

	// 全局请求（keepalive 之类）不用管。
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "只支持 session 通道")
			continue
		}
		ch, requests, err := newCh.Accept()
		if err != nil {
			return
		}
		go s.handleSession(ch, requests)
	}
}

func (s *Server) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()

	for req := range reqs {
		switch req.Type {
		case "subsystem":
			// payload: 4 字节长度 + 子系统名
			if len(req.Payload) < 4 || string(req.Payload[4:]) != "sftp" {
				_ = req.Reply(false, nil)
				return
			}
			_ = req.Reply(true, nil)
			srv, err := sftp.NewServer(ch)
			if err != nil {
				return
			}
			_ = srv.Serve()
			_ = srv.Close()
			return

		case "exec":
			cmd := ""
			if len(req.Payload) > 4 {
				cmd = string(req.Payload[4:])
			}
			_ = req.Reply(true, nil)
			_, _ = ch.Write([]byte(s.exec(cmd)))
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			return

		default:
			_ = req.Reply(false, nil)
		}
	}
}

// exec 只实现「进程在不在」用的那几条命令。
func (s *Server) exec(cmd string) string {
	s.mu.Lock()
	s.execLog = append(s.execLog, cmd)
	s.mu.Unlock()

	// 测试用的慢命令：sleep <秒>。
	//
	// 让调用方能真的验证「超时」和「取消」这两条路 ——
	// 假服务器平时秒回，测不出「远端卡住时能不能打断」。
	if strings.HasPrefix(cmd, "sleep ") {
		d, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(cmd, "sleep ")))
		if err == nil && d > 0 {
			time.Sleep(time.Duration(d) * time.Second)
		}
		return "slept\n"
	}

	// 基线脚本（部署前扫同名进程）：输出 __BASE__ + 每行「进程号 端口...」。
	//
	// 口径必须跟探活脚本一致 —— 假服务器要装作「部署前就已经有一个同名应用
	// 进程占着 9500」，探活才会正确判成「端口被部署前就存在的旧进程占着」，
	// 而不是「端口在监听就算成功」。
	//
	// 不这么装的话，自动回滚那两条端到端用例会反过来失败：
	// 探活以为端口是新进程占的 → 判就绪 → 部署成功 → 用例的预期正好相反。
	if strings.Contains(cmd, "__BASE__") {
		if s.alivePID > 0 {
			return fmt.Sprintf("__BASE__\n%d 9500\n", s.alivePID)
		}
		return "__BASE__\n"
	}

	// 探活脚本：格式跟真机一致（__PID__ / __PIDS__ / __PORTS__ / __HTTP__）。
	//
	// 假服务器不会真的跑 shell，所以按「那个活着的 pid」拼一份输出 ——
	// 这样「探活 → 判定 → 稳定观察期」这条链在测试里也能真跑。
	if strings.Contains(cmd, "__PIDS__") {
		if s.alivePID > 0 {
			return fmt.Sprintf("__PID__\n%d\n__PIDS__\n%d\n__PORTS__\n9500:1:000:%d\n__HTTP__\n-",
				s.alivePID, s.alivePID, s.alivePID)
		}
		return "__PID__\n\n__PIDS__\n\n__PORTS__\n__HTTP__\n-"
	}

	// 进程扫描：假装扫到了那个活着的 pid。
	if strings.Contains(cmd, livenessMarker) {
		if s.alivePID > 0 {
			return fmt.Sprintf("__DT_PID__ %d\n__DT_PORTS__ 9500\n", s.alivePID)
		}
		return "__DT_PID__ \n__DT_PORTS__ \n"
	}

	// 远端实况采集：给一份固定的、格式正确的输出，
	// 这样「采集 → 解析」这条路径在测试里也能真的跑通。
	if strings.Contains(cmd, factsMarker) {
		return factsMarker + `
HOSTNAME=fake-host
OS=Fake Linux
KERNEL=Fake 1.0
ARCH=x86_64
CORES=4
LOAD=0.10 0.20 0.30
UPTIME=12345.67
JAVA=openjdk version "17.0.9"
MEM=8192 4096 3072
DISK=51200 20480 30720 40% /
` + "###DTPORT###" + `
SRC=ss
INUSE=0
OWNER=
`
	}

	// 历史版本列表：脚本长这样（cd 到目录 + 循环 stat + printf）。
	//
	// 假服务器不会真的跑 shell，所以这里从命令里把目录和 jar 名抠出来，
	// 直接读本地那个 .dt-history 目录 —— 有几个版本就列几个，
	// 没有就返回空。这样"没有历史版本"和"有历史版本"两种情况都能测。
	if strings.Contains(cmd, ".dt-history") && strings.Contains(cmd, "printf") {
		return listHistory(cmd)
	}

	// 历史备份：假装 cp 成功了，还原点是一个固定的文件名。
	if m := histNameRE.FindStringSubmatch(cmd); m != nil {
		return fmt.Sprintf("%s.1700000000\n", m[1])
	}

	m := killRE.FindStringSubmatch(cmd)
	if m == nil {
		return ""
	}
	pid, err := strconv.Atoi(m[1])
	if err != nil {
		return "dead\n"
	}
	if pid == s.alivePID {
		return "alive\n"
	}
	return "dead\n"
}

// RemotePath 把本地路径写成这台假服务器能认的远端路径。
//
// Windows 上要写成 "/C:/Users/..." 的形式 —— SFTP 服务端认这种带盘符的路径，
// 才能落到我们指定的目录里，而不是真的去动 C:\app。
func RemotePath(local string) string {
	if os.PathSeparator == '\\' {
		return "/" + filepath.ToSlash(local)
	}
	return local
}

// listDirRE 从命令里抠出 `cd '<目录>'` 的目录部分。
var listDirRE = regexp.MustCompile(`cd '([^']*)'`)

// listJarRE 从命令里抠出历史文件的 glob 前缀（jar 名）。
var listJarRE = regexp.MustCompile(`\.dt-history'/'([^']+)'\.\*`)

// listHistory 假装跑一遍历史版本列表脚本。
//
// 输出格式跟真脚本一模一样：文件名 \t 修改时间(秒) \t 字节数。
// 直接读本地那个 .dt-history 目录 —— 有几个版本就列几个，没有就返回空。
func listHistory(cmd string) string {
	mDir := listDirRE.FindStringSubmatch(cmd)
	mJar := listJarRE.FindStringSubmatch(cmd)
	if mDir == nil || mJar == nil {
		return ""
	}
	dir := localFromRemote(mDir[1])
	jarBase := mJar[1]

	entries, err := os.ReadDir(filepath.Join(dir, ".dt-history"))
	if err != nil {
		return ""
	}
	var sb strings.Builder
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, jarBase+".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		fmt.Fprintf(&sb, "%s\t%d\t%d\n", name, info.ModTime().Unix(), info.Size())
	}
	return sb.String()
}

// localFromRemote 把远端路径还原成本地路径。
//
// 远端路径在 Windows 上是 "/C:/Users/..."，去掉那个开头的斜杠就是本地路径。
func localFromRemote(p string) string {
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		c := p[1]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return p[1:]
		}
	}
	return p
}
