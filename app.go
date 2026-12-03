package main

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"sync"
	"time"

	"deploytool/internal/deploy"
	"deploytool/internal/proc"
	"deploytool/internal/sshx"
	"deploytool/internal/store"
	"deploytool/internal/wintask"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed help.md
var helpMarkdown string

//go:embed script_template.md
var scriptTemplateMarkdown string

// App 是暴露给前端的应用实例。
type App struct {
	ctx   context.Context
	store *store.Store

	mu      sync.Mutex
	ready   bool
	cancel  context.CancelFunc
	running bool
}

// NewApp 创建应用实例。
func NewApp() *App { return &App{} }

// onStartup Wails 启动回调：此处只做轻量准备，窗口可以先亮起来。
func (a *App) onStartup(ctx context.Context) {
	benchLog("OnStartup 回调（WebView2 窗口已创建）")
	a.ctx = ctx
	go a.initStore()
}

// ReportFrontendReady 由前端在首次渲染完成后调用，用于测量启动耗时。
func (a *App) ReportFrontendReady(pageMs float64) {
	benchLog("前端首屏就绪（页面内计时 %.0f ms）", pageMs)
}

// onShutdown Wails 退出回调。
func (a *App) onShutdown(ctx context.Context) {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
	if a.store != nil {
		_ = a.store.Close()
	}
}

// initStore 打开数据库。放到后台线程，避免拖慢窗口显示。
func (a *App) initStore() {
	st, err := store.Open()
	if err != nil {
		runtime.EventsEmit(a.ctx, "store:error", err.Error())
		return
	}
	a.store = st
	a.mu.Lock()
	a.ready = true
	a.mu.Unlock()
	benchLog("数据库就绪：%s", st.Path())
	runtime.EventsEmit(a.ctx, "store:ready", map[string]any{
		"path": st.Path(),
	})
}

// requireStore 取一个可用 store。
func (a *App) requireStore() (*store.Store, error) {
	a.mu.Lock()
	st, ok := a.store, a.ready
	a.mu.Unlock()
	if !ok || st == nil {
		return nil, fmt.Errorf("数据库尚未就绪")
	}
	return st, nil
}

// IsReady 前端据此决定是否显示加载骨架。
func (a *App) IsReady() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ready
}

// ─── 服务器 ──────────────────────────────────────────────────────────────────

// ListServers 返回全部服务器。
func (a *App) ListServers() ([]store.Server, error) {
	st, err := a.requireStore()
	if err != nil {
		return nil, err
	}
	return st.ListServers()
}

// SaveServer 新增或更新服务器。password 留空表示保持原密码。
func (a *App) SaveServer(s store.Server, password string) (int, error) {
	st, err := a.requireStore()
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(s.Name) == "" {
		return 0, fmt.Errorf("服务器名称不能为空")
	}
	if strings.TrimSpace(s.IP) == "" {
		return 0, fmt.Errorf("IP 地址不能为空")
	}
	if s.Port <= 0 || s.Port > 65535 {
		return 0, fmt.Errorf("端口号必须在 1-65535 之间")
	}
	if strings.TrimSpace(s.Username) == "" {
		return 0, fmt.Errorf("用户名不能为空")
	}
	return st.SaveServer(s, password)
}

// DeleteServer 删除服务器及其下应用。
func (a *App) DeleteServer(id int) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.DeleteServer(id)
}

// GetServerPassword 解密返回服务器密码明文，供「编辑服务器」弹窗回显。
//
// 只在本机调用：DPAPI 密文与当前登录账户绑定，明文不会落盘，
// 与旧版 PyQt6 编辑服务器时回填密码的做法一致。
func (a *App) GetServerPassword(id int) (string, error) {
	st, err := a.requireStore()
	if err != nil {
		return "", err
	}
	return st.GetServerPassword(id)
}

// ─── 应用 ────────────────────────────────────────────────────────────────────

// ListApps 返回全部应用。
func (a *App) ListApps() ([]store.App, error) {
	st, err := a.requireStore()
	if err != nil {
		return nil, err
	}
	return st.ListApps()
}

// SaveApp 新增或更新应用。
func (a *App) SaveApp(ap store.App) (int, error) {
	st, err := a.requireStore()
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(ap.Name) == "" {
		return 0, fmt.Errorf("应用名称不能为空")
	}
	if strings.TrimSpace(ap.JarName) == "" {
		return 0, fmt.Errorf("Jar 包名不能为空")
	}
	// 启动脚本留空是**允许**的 —— 部署时走默认启动（java -jar）。
	if ap.ServerID <= 0 {
		return 0, fmt.Errorf("请选择所属服务器")
	}
	// 服务端口填了就按它判定就绪，范围要合法。
	if ap.ProbePort < 0 || ap.ProbePort > 65535 {
		return 0, fmt.Errorf("服务端口必须是 1-65535 之间的数字")
	}
	return st.SaveApp(ap)
}

// SetAppProbe 开关某个应用的启动探活。
//
// 控制台右上角有个探活开关，点一下就切这个 —— 不用去应用配置里翻。
func (a *App) SetAppProbe(appID int, enabled bool) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.SetAppProbe(appID, enabled)
}

// DeleteApp 删除应用。
func (a *App) DeleteApp(id int) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.DeleteApp(id)
}

// MoveApp 把应用移动到另一台服务器。
func (a *App) MoveApp(appID, serverID int) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.MoveApp(appID, serverID)
}

// CopyApp 返回一份应用副本（用于「复制应用」对话框预填）。
func (a *App) CopyApp(id int) (store.App, error) {
	st, err := a.requireStore()
	if err != nil {
		return store.App{}, err
	}
	ap, err := st.GetApp(id)
	if err != nil {
		return store.App{}, err
	}
	ap.ID = 0
	ap.Name = ap.Name + "_copy"
	return ap, nil
}

// ─── 设置 / 历史 ─────────────────────────────────────────────────────────────

// GetSettings 读取全局设置。
func (a *App) GetSettings() (store.Settings, error) {
	st, err := a.requireStore()
	if err != nil {
		return store.Settings{}, err
	}
	return st.GetSettings(), nil
}

// SaveSettings 保存全局设置。
func (a *App) SaveSettings(s store.Settings) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.SaveSettings(s)
}

// ListHistory 返回部署历史。
func (a *App) ListHistory(limit int) ([]store.HistoryItem, error) {
	st, err := a.requireStore()
	if err != nil {
		return nil, err
	}
	return st.ListHistory(limit)
}

// HelpText 返回使用说明（Markdown）。
func (a *App) HelpText() string { return helpMarkdown }

// ScriptTemplate 返回启动脚本模板（Markdown）。
//
// 工具已知的信息（Jar 包名、远端部署目录）直接替进去，
// 剩下的 {{PORT}} / {{ACTIVE_PROFILE}} / {{OOM_NAME}} 留着不动 ——
// 那三样只有用户知道，模板里也写了对照表，照着填就行。
//
// appID 传 0（或取不到应用）就返回原始模板，不报错。
func (a *App) ScriptTemplate(appID int) (string, error) {
	tmpl := scriptTemplateMarkdown
	if appID <= 0 {
		return tmpl, nil
	}
	st, err := a.requireStore()
	if err != nil {
		return tmpl, nil
	}
	ap, err := st.GetApp(appID)
	if err != nil {
		return tmpl, nil
	}
	return fillScriptTemplate(tmpl, ap.JarName, ap.ServerPath), nil
}

// fillScriptTemplate 把模板里已知的占位符替掉。
//
// 只替工具确实知道的两个：Jar 包名、远端部署目录。
// 端口、profile、OOM 名这些用户才知道，留着 {{...}} 让用户自己填 ——
// 模板里的对照表写明了每个占位符填什么。
func fillScriptTemplate(tmpl, jarName, remoteDir string) string {
	return strings.NewReplacer(
		"{{JAR_NAME}}", strings.TrimSpace(jarName),
		"{{REMOTE_DIR}}", strings.TrimSpace(remoteDir),
	).Replace(tmpl)
}

// ─── 服务器分组 ────────────────────────────────────────────────────────────────

// ListGroups 返回全部分组（侧边栏的「文件夹」）。
func (a *App) ListGroups() ([]store.Group, error) {
	st, err := a.requireStore()
	if err != nil {
		return nil, err
	}
	return st.ListGroups()
}

// CreateGroup 新建一个分组。
func (a *App) CreateGroup(name string) (int, error) {
	st, err := a.requireStore()
	if err != nil {
		return 0, err
	}
	return st.CreateGroup(name)
}

// RenameGroup 重命名分组。
func (a *App) RenameGroup(oldName, newName string) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.RenameGroup(oldName, newName)
}

// DeleteGroup 删除分组，其下服务器回到未归类。
func (a *App) DeleteGroup(name string) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.DeleteGroup(name)
}

// MoveServersToGroup 把若干台服务器移动到指定分组。group 传空字符串表示移出分组。
func (a *App) MoveServersToGroup(serverIDs []int, group string) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.MoveServersToGroup(serverIDs, group)
}

// ─── 主机密钥 ────────────────────────────────────────────────────────────────

// ListHostKeys 返回已信任的主机密钥。
func (a *App) ListHostKeys() ([]store.HostKey, error) {
	st, err := a.requireStore()
	if err != nil {
		return nil, err
	}
	return st.ListHostKeys()
}

// ForgetHostKey 删除一条主机密钥记录，用于服务器重装后重新信任。
func (a *App) ForgetHostKey(host string, port int) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	return st.DeleteHostKey(host, port)
}

// ─── 连接测试 ────────────────────────────────────────────────────────────────

// TestResult 连接测试结果。
type TestResult struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	Fingerpri string `json:"fingerprint"`
}

// TestConnection 测试 SSH 连通性。
func (a *App) TestConnection(host string, port int, user, password string) TestResult {
	if port <= 0 {
		port = 22
	}
	if strings.TrimSpace(host) == "" || strings.TrimSpace(user) == "" {
		return TestResult{OK: false, Message: "IP 地址和用户名不能为空"}
	}

	st, err := a.requireStore()
	if err != nil {
		return TestResult{OK: false, Message: err.Error()}
	}

	known, has := st.GetHostKey(host, port)
	check := func(fp string) error {
		if has && fp != known {
			return fmt.Errorf("主机密钥指纹不一致：已记录 %s，本次 %s。可能存在中间人攻击，或服务器已重装。", known, fp)
		}
		return nil
	}

	conn, info, err := sshx.Dial(host, port, user, password, 10*time.Second, check)
	if err != nil {
		return TestResult{OK: false, Message: err.Error()}
	}
	defer conn.Close()

	if !has {
		st.SaveHostKey(host, port, info.Fingerprint, info.KeyType)
	}
	return TestResult{
		OK:        true,
		Message:   fmt.Sprintf("连接成功：%s@%s:%d", user, host, port),
		Fingerpri: info.Fingerprint,
	}
}

// ─── 部署 ────────────────────────────────────────────────────────────────────

// DeployLogEvent 一条日志事件。
type DeployLogEvent struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	TS    string `json:"ts"`
}

// DeployProgressEvent 进度事件。
type DeployProgressEvent struct {
	Pct   int    `json:"pct"`
	Phase string `json:"phase"`
}

// DeployDoneEvent 结束事件。
type DeployDoneEvent struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	// Phase 结束时的阶段。成功为 done，失败为卡住的那一步，
	// 前端据此把步骤条停在正确的位置。
	Phase string `json:"phase"`
	// DurationMs 从点击「部署」到结束的总耗时（毫秒）。
	DurationMs int64 `json:"durationMs"`
	// StartupMs 从启动脚本执行完到探活确认应用起来的耗时（毫秒）。
	StartupMs int64 `json:"startupMs"`
	// StartupSource 探活判定来源：log / http / port。
	// 只有 log 说明那个耗时是应用自报的真实启动耗时。
	StartupSource string `json:"startupSource"`
	// StartupPort 探活判定用的端口（0 = 没拿到端口）。
	StartupPort int `json:"startupPort"`
}

// StartDeploy 启动一次部署（异步）。
func (a *App) StartDeploy(appID int) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}

	a.mu.Lock()
	if a.running {
		a.mu.Unlock()
		return fmt.Errorf("已有部署任务正在执行")
	}
	a.running = true
	a.mu.Unlock()

	ap, err := st.GetApp(appID)
	if err != nil {
		a.mu.Lock()
		a.running = false
		a.mu.Unlock()
		return fmt.Errorf("读取应用配置失败: %w", err)
	}
	// 密码为空**不在这里**直接返回 —— 交给部署前的环境预检统一报。
	//
	// 这里直接返回的话，用户只能看到"密码没填"这一条，
	// 其它没配好的地方（JDK、Maven、本地项目路径…）要等改完密码再点一次部署才看得到。
	srv, password, err := st.GetServer(ap.ServerID)
	if err != nil {
		a.mu.Lock()
		a.running = false
		a.mu.Unlock()
		return fmt.Errorf("读取服务器配置失败: %w", err)
	}

	settings := st.GetSettings()

	known, has := st.GetHostKey(srv.IP, srv.Port)
	check := func(fp string) error {
		if has && fp != known {
			return fmt.Errorf("主机密钥指纹不一致：已记录 %s，本次 %s。\n可能存在中间人攻击，或服务器已重装。\n如确认无误，请到「设置 → 主机密钥」删除记录后重试。", known, fp)
		}
		return nil
	}
	onHostKey := func(fp, keyType string) {
		if !has {
			st.SaveHostKey(srv.IP, srv.Port, fp, keyType)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.cancel = cancel
	a.mu.Unlock()

	runtime.EventsEmit(a.ctx, "deploy:start", map[string]any{"appId": ap.ID, "appName": ap.Name})

	// 部署开始：把上一次的部署结果从任务栏图标上清掉，
	// 换成应用自己的图标（绿色对勾 / 红色叉只在有结果时出现）。
	wintask.Reset(windowClassName)

	// 点击「部署」的时刻 —— 用来算总耗时。
	startedAt := time.Now()

	go func() {
		defer func() {
			a.mu.Lock()
			a.cancel = nil
			a.running = false
			a.mu.Unlock()
		}()

		result := deploy.Run(ctx, deploy.Options{
			App:          ap,
			Password:     password,
			Settings:     settings,
			HostKeyCheck: check,
			OnHostKey:    onHostKey,
			Log: func(level, text string) {
				runtime.EventsEmit(a.ctx, "deploy:log", DeployLogEvent{
					Level: level,
					Text:  text,
					TS:    time.Now().Format("15:04:05"),
				})
			},
			Progress: func(pct int, phase string) {
				runtime.EventsEmit(a.ctx, "deploy:progress", DeployProgressEvent{Pct: pct, Phase: phase})
			},
		})

		status := "success"
		if !result.OK {
			status = "failed"
			if strings.Contains(result.Err, "取消") {
				status = "cancelled"
			}
		}
		durationMs := time.Since(startedAt).Milliseconds()
		st.AddHistory(ap.ID, ap.Name, ap.JarName, ap.IP, status, durationMs, result.StartupMs)

		// 部署结束：任务栏图标换成状态色（绿勾 / 红叉）并闪烁，
		// 用户切到别的窗口时也能一眼看到"成了还是败了"。
		if err := wintask.Notify(windowClassName, taskStateFor(status)); err != nil {
			// 换图标失败不该影响部署结果本身。
			benchLog("任务栏图标更新失败: %v", err)
		}

		runtime.EventsEmit(a.ctx, "deploy:done", DeployDoneEvent{
			OK:            result.OK,
			Error:         result.Err,
			Phase:         result.Phase,
			DurationMs:    durationMs,
			StartupMs:     result.StartupMs,
			StartupSource: result.StartupSource,
			StartupPort:   result.StartupPort,
		})
	}()

	return nil
}

// CancelDeploy 取消当前部署。
func (a *App) CancelDeploy() error {
	a.mu.Lock()
	cancel := a.cancel
	a.mu.Unlock()
	if cancel == nil {
		return fmt.Errorf("当前没有正在执行的部署")
	}
	cancel()
	return nil
}

// ─── 辅助 ────────────────────────────────────────────────────────────────────

// taskStateFor 把部署状态映射成任务栏图标状态。
//
// 取消不算失败 —— 不给红叉，图标恢复原样（StateIdle）。
func taskStateFor(status string) wintask.State {
	switch status {
	case "success":
		return wintask.StateSuccess
	case "failed":
		return wintask.StateFailed
	default:
		return wintask.StateIdle
	}
}

// ChooseDirectory 弹出目录选择框。
func (a *App) ChooseDirectory(title, current string) (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            title,
		DefaultDirectory: current,
	})
}

// RevealPath 在文件管理器中打开指定路径。
//
// 目录直接打开；文件则定位并选中该文件。
// 真正的实现走 ShellExecuteW（见 internal/proc/reveal_windows.go）——
// 之前用 `explorer.exe <path>` + SW_HIDE 启动，窗口被隐藏成不可见，
// 用户点了完全没反应。
func (a *App) RevealPath(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("路径为空")
	}
	return proc.Reveal(path)
}
