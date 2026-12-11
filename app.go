package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"deploytool/internal/deploy"
	"deploytool/internal/gitx"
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
	// quitting 置位表示"用户已经明确要求退出"（托盘菜单的「退出」）。
	//
	// Wails 的 runtime.Quit 也会走 OnBeforeClose，而 OnBeforeClose 里
	// 有"收进托盘"的逻辑 —— 不置这个位，退出请求会被当成"关窗口"，
	// 结果程序永远退不掉。
	quitting bool
}

// NewApp 创建应用实例。
func NewApp() *App { return &App{} }

// onStartup Wails 启动回调：此处只做轻量准备，窗口可以先亮起来。
func (a *App) onStartup(ctx context.Context) {
	benchLog("OnStartup 回调（WebView2 窗口已创建）")
	a.ctx = ctx
	go a.initStore()
	// 清掉上次异常退出留下的临时副本目录（一个就是几百 MB）。
	// 放后台做 —— 不能拖慢窗口亮起来。
	go func() {
		removed := deploy.SweepStaleTempDirs()
		if len(removed) == 0 {
			return
		}
		benchLog("清掉了 %d 个残留的临时目录", len(removed))
		for _, p := range removed {
			benchLog("  已删除 %s", p)
		}
	}()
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

// SaveServer 新增或更新服务器。
//
// password / auth 里的私钥留空表示保持原值不变。
// authType 决定用哪种方式认证：password（默认）或 key。
func (a *App) SaveServer(s store.Server, password string, auth store.ServerAuth) (int, error) {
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
	authType := strings.TrimSpace(s.AuthType)
	if authType == "" {
		authType = store.AuthTypePassword
	}
	if authType != store.AuthTypePassword && authType != store.AuthTypeKey {
		return 0, fmt.Errorf("未知的认证方式：%s", authType)
	}
	// 密码是单独传的（历史原因），塞进 auth 里一起处理。
	auth.Password = password

	// 私钥贴错了要当场说清楚，别等到部署时连不上才回头找原因。
	if strings.TrimSpace(auth.PrivateKey) != "" {
		if err := sshx.ValidatePrivateKey(auth.PrivateKey, auth.Passphrase); err != nil {
			return 0, err
		}
	}
	s.AuthType = authType
	return st.SaveServer(s, auth)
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

// ListBranches 读本地项目目录的 Git 分支情况，给「新增/编辑应用」弹窗用。
//
// 不返回 error：不是仓库 / 没装 git 都不是错误，只是"选不了分支"，
// 那种情况退回到老行为（直接用当前目录打包）就行，不该拦着用户部署。
// 原因写在返回值的 Message 里，界面直接显示。
func (a *App) ListBranches(projectPath string) gitx.RepoInfo {
	return gitx.Inspect(projectPath)
}

// BranchCheck 部署前的分支核对结果。
type BranchCheck struct {
	// Selected 应用配置里指定的部署分支（没配就是空串）。
	Selected string `json:"selected"`
	// Current 本地当前在哪个分支上（读不到就是空串）。
	Current string `json:"current"`
	// Differs 两个分支不一致 —— 也就是"这次打的不是本地正在改的那个分支"。
	Differs bool `json:"differs"`
	// Message 说给用户听的话，界面直接显示。
	Message string `json:"message"`
}

// DeployBranchCheck 核对「这次要打的分支」和「本地当前分支」一不一样。
//
// 不一致时界面要弹二次确认 —— 用户很容易忘了自己配的是哪个分支，
// 打错分支上线是很疼的事。一致时不弹窗，不给老用户添麻烦。
func (a *App) DeployBranchCheck(appID int) (BranchCheck, error) {
	st, err := a.requireStore()
	if err != nil {
		return BranchCheck{}, err
	}
	ap, err := st.GetApp(appID)
	if err != nil {
		return BranchCheck{}, err
	}
	return branchCheckFor(ap.LocalProjectPath, ap.Branch), nil
}

// branchCheckFor 核对分支 —— 不碰数据库，单独拎出来方便单测。
func branchCheckFor(projectPath, selected string) BranchCheck {
	selected = strings.TrimSpace(selected)
	ch := BranchCheck{Selected: selected}

	// 本地当前分支**总是**读一次。
	//
	// 界面上的「部署分支」徽标要能告诉用户"现在实际在哪个分支上"——
	// 没指定部署分支的时候（跟随当前分支）更需要知道这件事。
	// 以前 selected 为空就直接 return，Current 永远是空的，
	// 徽标点了没反应（用户 12-08 10:10 反馈）。
	cur, err := gitx.CurrentBranch(strings.TrimSpace(projectPath))
	if err == nil {
		ch.Current = cur
	}

	if selected == "" {
		// 没指定分支 —— 没什么可核对的，直接发。
		switch {
		case cur != "":
			ch.Message = "未指定部署分支，将用当前工作目录（" + cur + " 分支）打包。"
		case err != nil:
			ch.Message = "未指定部署分支，将用当前工作目录打包（读不到本地分支：" + err.Error() + "）。"
		default:
			ch.Message = "未指定部署分支，将用当前工作目录打包。"
		}
		return ch
	}
	if err != nil {
		// 读不到本地分支（非 git 仓库 / 没装 git）—— 不拦人。
		ch.Message = "读不到本地当前分支（" + err.Error() + "），将按「" + selected + "」分支打包。"
		return ch
	}
	if cur == selected {
		ch.Message = "本地就在「" + selected + "」分支上，将用当前工作目录打包。"
		return ch
	}
	ch.Differs = true
	ch.Message = "本次要部署的是「" + selected + "」分支，本地当前在「" + cur + "」分支。\n\n" +
		"打包用的是「" + selected + "」分支已提交的内容；你本地的工作目录（" + cur +
		" 分支、未提交改动）完全不受影响。\n\n确定要部署吗？"
	return ch
}

// SetAppBranch 改某个应用打包时用的分支。
//
// 界面上就是详情页标题下面那个分支徽标 —— 点开选一个分支就存进去，
// 不用去「编辑应用」弹窗里翻（用户 12-08 11:57 提的）。
//
// branch 传空串 = 跟随本地当前分支。
//
// **分支名必须是本地仓库里真实存在的分支** ——
// 既防手滑打错名字，也防路径穿越（分支名会被拼进 git 命令）。
func (a *App) SetAppBranch(appID int, branch string) error {
	st, err := a.requireStore()
	if err != nil {
		return err
	}
	ap, err := st.GetApp(appID)
	if err != nil {
		return err
	}
	b := strings.TrimSpace(branch)
	if err := validateBranchName(ap.LocalProjectPath, b); err != nil {
		return err
	}
	// 空串 = 跟随本地当前分支（老行为：直接用当前工作目录打包）。
	return st.SetAppBranch(appID, b)
}

// validateBranchName 校对这个分支名能不能用 —— 不碰数据库，单独拎出来方便单测。
//
// 空串合法（= 跟随本地当前分支）。
//
// 非空时必须**真的存在于本地仓库里**：
//   - 防手滑打错名字（打错分支上线是很疼的事）；
//   - 防路径穿越（分支名会被拼进 git 命令）；
//   - 远程分支（origin/main 这种形式）也在列表里，允许选 ——
//     它是 git archive 能导出的合法 ref。
func validateBranchName(projectPath, branch string) error {
	b := strings.TrimSpace(branch)
	if b == "" {
		return nil
	}
	// 分支名里带反斜杠（Windows 路径分隔符）肯定不对；
	// 斜杠是允许的 —— 远程分支就是 origin/main 这种形式。
	if strings.Contains(b, "\\") || strings.Contains(b, "..") {
		return fmt.Errorf("分支名不合法：%s", b)
	}
	info := gitx.Inspect(projectPath)
	if !info.IsRepo {
		return fmt.Errorf("选不了分支：%s", info.Message)
	}
	for _, br := range info.Branches {
		if br.Name == b {
			return nil
		}
	}
	return fmt.Errorf("本地没有「%s」这个分支", b)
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

// ListHistoryPage 返回部署历史的一页（新的在前）。
//
// 每页 10 条 —— 部署历史只是留个底的辅助功能，没必要一次铺开。
// pageSize 传 0 就用默认的每页 10 条。
//
// order 传排序方式（time_desc / time_asc / duration_desc / duration_asc /
// status / app_name / server_ip），传空或非法值按时间倒序。
func (a *App) ListHistoryPage(page, pageSize int, order string) (store.HistoryPage, error) {
	st, err := a.requireStore()
	if err != nil {
		return store.HistoryPage{}, err
	}
	return st.ListHistoryPage(page, pageSize, store.HistoryOrder(order))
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

// ImportSummary 导入结果摘要（给前端显示）。
type ImportSummary struct {
	// Path 导入的文件路径。
	Path string `json:"path"`
	store.ImportResult
}

// ExportConfig 把当前配置导出成一个 JSON 文件。
//
// 走系统「另存为」对话框，用户自己决定存到哪。返回落盘路径，
// 用户取消时返回空串。
//
// 导出文件里**不含密码和私钥** —— 那些用 DPAPI 加密，
// 密文跟当前 Windows 账户绑定，搬到别的机器上解不开。
func (a *App) ExportConfig() (string, error) {
	st, err := a.requireStore()
	if err != nil {
		return "", err
	}
	if a.ctx == nil {
		return "", fmt.Errorf("后端未就绪")
	}
	cfg, err := st.ExportConfig()
	if err != nil {
		return "", err
	}
	data, err := store.MarshalConfig(cfg)
	if err != nil {
		return "", err
	}

	name := fmt.Sprintf("deploy-tool-config-%s.json", time.Now().Format("20060102-150405"))
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "导出配置",
		DefaultFilename: name,
		Filters: []runtime.FileFilter{
			{DisplayName: "配置文件 (*.json)", Pattern: "*.json"},
		},
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return "", nil // 用户取消了
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("写配置文件失败: %w", err)
	}
	return path, nil
}

// ImportConfig 从 JSON 文件导入配置。
//
// 走系统「打开文件」对话框。导入是**合并**，不是覆盖：
// 认得出的服务器 / 应用就地更新，认不上的新建。
func (a *App) ImportConfig() (ImportSummary, error) {
	st, err := a.requireStore()
	if err != nil {
		return ImportSummary{}, err
	}
	if a.ctx == nil {
		return ImportSummary{}, fmt.Errorf("后端未就绪")
	}

	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "导入配置",
		Filters: []runtime.FileFilter{
			{DisplayName: "配置文件 (*.json)", Pattern: "*.json"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return ImportSummary{}, err
	}
	if strings.TrimSpace(path) == "" {
		return ImportSummary{}, fmt.Errorf("用户取消了导入")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return ImportSummary{}, fmt.Errorf("读配置文件失败: %w", err)
	}
	cfg, err := store.ParseConfig(data)
	if err != nil {
		return ImportSummary{}, err
	}
	res, err := st.ImportConfig(cfg)
	if err != nil {
		return ImportSummary{}, err
	}
	return ImportSummary{Path: path, ImportResult: res}, nil
}

// ─── 连接测试 ────────────────────────────────────────────────────────────────

// TestResult 连接测试结果。
type TestResult struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	Fingerpri string `json:"fingerprint"`
}

// TestConnection 测试 SSH 连通性。
//
// auth 里可以给密码、也可以给私钥 —— 两种都能试。
func (a *App) TestConnection(host string, port int, user string, auth store.ServerAuth) TestResult {
	if port <= 0 {
		port = 22
	}
	if strings.TrimSpace(host) == "" || strings.TrimSpace(user) == "" {
		return TestResult{OK: false, Message: "IP 地址和用户名不能为空"}
	}
	if auth.Empty() {
		return TestResult{OK: false, Message: "请填写密码或私钥"}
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

	conn, info, err := sshx.Dial(host, port, user, sshAuth("", auth), 10*time.Second, check)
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
	// RolledBack 这次失败之后已经自动回滚了（线上跑的是旧版本）。
	RolledBack bool `json:"rolledBack"`
	// Cancelled 用户中途点了取消。
	//
	// **取消不是失败** —— 用户按了取消只是"别继续了"，
	// 前端要写「部署已取消」，不能写「部署失败：部署已取消」。
	Cancelled bool `json:"cancelled"`
}

// ─── 日志批处理 ──────────────────────────────────────────────────────────────
//
// Maven 打包能刷出几千行日志。原来是**一行一个事件**：每行一次 IPC 往返 +
// 前端一次 setState（还带一次 O(n) 数组复制），几千行下来就是几千次
// React 提交，界面明显卡。
//
// 攒 50ms 发一批：前端提交次数从「几千次」降到「每秒 20 次」，
// 单批里复制一次数组而不是每行复制一次。

const (
	// logBatchWindow 攒多久发一批。
	logBatchWindow = 50 * time.Millisecond
	// logBatchMax 单批最多多少条 —— 攒够了不等窗口直接发，
	// 免得一次把前端塞太多。
	logBatchMax = 400
)

// logBatcher 把日志事件攒成批发给前端。
type logBatcher struct {
	ctx context.Context

	mu    sync.Mutex
	buf   []DeployLogEvent
	timer *time.Timer
}

func newLogBatcher(ctx context.Context) *logBatcher {
	return &logBatcher{ctx: ctx}
}

// add 追加一条日志。
func (b *logBatcher) add(e DeployLogEvent) {
	b.mu.Lock()
	b.buf = append(b.buf, e)
	full := len(b.buf) >= logBatchMax
	if b.timer == nil && !full {
		b.timer = time.AfterFunc(logBatchWindow, b.flush)
	}
	b.mu.Unlock()

	if full {
		b.flush()
	}
}

// flush 把攒着的日志一次性发出去。
func (b *logBatcher) flush() {
	b.mu.Lock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	if len(b.buf) == 0 {
		b.mu.Unlock()
		return
	}
	batch := b.buf
	b.buf = nil
	b.mu.Unlock()

	runtime.EventsEmit(b.ctx, "deploy:logs", batch)
}

// ConfirmCloseIfRunning 部署进行中时关窗口要拦一下。
//
// 返回 true = 阻止关闭（Wails OnBeforeClose 的约定）。
//
// 以前是 `onShutdown` 里直接 cancel —— 用户点了关闭，正在跑的部署就被静默杀掉，
// 远端可能停在「jar 传完、脚本跑完、应用没起来」的中间态，日志也全丢了。
func (a *App) ConfirmCloseIfRunning() bool {
	a.mu.Lock()
	running := a.running
	quitting := a.quitting
	a.mu.Unlock()
	if quitting {
		// 用户已经在托盘菜单里确认过退出了，别再问一遍
		//（runtime.Quit 也会走 OnBeforeClose，不挡一下会弹两次）。
		return false
	}
	if !running {
		return false
	}

	// 注意：Wails v2.10.2 的 Windows 实现**完全忽略** MessageDialogOptions.Buttons ——
	// QuestionDialog 只会弹系统自带的「是/否」（见 calculateMessageDialogFlags），
	// 返回值也只有 "Yes"/"No"/""。所以按钮含义必须写进正文，
	// 默认按钮设成「否」—— 手滑按回车不会把部署杀掉。
	choice, err := runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
		Type:  runtime.QuestionDialog,
		Title: "部署进行中",
		Message: "正在部署，关闭窗口会中断这次部署。\n" +
			"远端可能停在「jar 已上传、脚本已执行」的中间状态。\n\n" +
			"是（Yes）= 中断并关闭\n" +
			"否（No）= 继续部署",
		DefaultButton: "No",
	})
	return closePrevented(choice, err)
}

// closePrevented 把 MessageDialog 的结果映射成「是否阻止关闭窗口」。
//
// 只有明确点了「是」才放行；点「否」、按 Esc 关掉对话框、对话框本身出错，
// 一律阻止 —— 宁可不关，也不能把正在跑的部署静默杀掉。
//
// 抽成纯函数是为了能单测：这条链路的返回值是 Wails 内部的字符串，
// 映射写反了不会有任何编译期或运行期提示。
func closePrevented(choice string, err error) bool {
	if err != nil {
		return true
	}
	return choice != "Yes"
}

// StartDeploy 启动一次部署（异步）。
//
// mode 取值：full（默认，完整流程）/ upload（跳过打包）/ restart（只重启）
// / rollback（回滚到 rollbackVersion 指定的历史 jar）。
// 传空串按 full 处理。
func (a *App) StartDeploy(appID int, mode string, rollbackVersion string) error {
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
	srv, auth, err := st.GetServer(ap.ServerID)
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

	runtime.EventsEmit(a.ctx, "deploy:start", map[string]any{
		"appId":   ap.ID,
		"appName": ap.Name,
		"mode":    mode,
	})

	// 部署开始：把上一次的部署结果从任务栏图标上清掉，
	// 换成应用自己的图标（绿色对勾 / 红色叉只在有结果时出现）。
	wintask.Reset(windowClassName)

	// 点击「部署」的时刻 —— 用来算总耗时。
	startedAt := time.Now()

	batcher := newLogBatcher(a.ctx)

	go func() {
		defer func() {
			a.mu.Lock()
			a.cancel = nil
			a.running = false
			a.mu.Unlock()
		}()

		result := deploy.Run(ctx, deploy.Options{
			App:             ap,
			Auth:            sshAuth(srv.AuthType, auth),
			Settings:        settings,
			Mode:            deploy.Mode(mode),
			RollbackVersion: rollbackVersion,
			HostKeyCheck:    check,
			OnHostKey:       onHostKey,
			Log: func(level, text string) {
				batcher.add(DeployLogEvent{
					Level: level,
					Text:  text,
					TS:    time.Now().Format("15:04:05"),
				})
			},
			Progress: func(pct int, phase string) {
				runtime.EventsEmit(a.ctx, "deploy:progress", DeployProgressEvent{Pct: pct, Phase: phase})
			},
			// 打包失败时把诊断结论单独发一个事件 ——
			// 前端渲染成「构建失败诊断」卡片，不用在几千行日志里翻。
			OnDiag: func(d *deploy.BuildDiag) {
				runtime.EventsEmit(a.ctx, "deploy:diag", d)
			},
		})

		status := deployStatus(result)
		durationMs := time.Since(startedAt).Milliseconds()
		st.AddHistory(ap.ID, ap.Name, ap.JarName, ap.IP, status, durationMs, result.StartupMs)

		// 部署结束：任务栏按钮开始闪，用户切到别的窗口时也能知道"跑完了"。
		// 只闪，不动图标 —— 换图标那条路实机上不可靠，已经整体去掉。
		if err := wintask.Notify(windowClassName, taskStateFor(status)); err != nil {
			// 起闪烁失败不该影响部署结果本身。
			benchLog("任务栏闪烁启动失败: %v", err)
		}

		// **先**把攒着的日志发完，**再**发结束事件 ——
		// 否则前端会先收到 done、把「运行中」状态收掉，最后几行日志才到。
		batcher.flush()

		runtime.EventsEmit(a.ctx, "deploy:done", DeployDoneEvent{
			OK:            result.OK,
			Error:         result.Err,
			Phase:         result.Phase,
			DurationMs:    durationMs,
			StartupMs:     result.StartupMs,
			StartupSource: result.StartupSource,
			StartupPort:   result.StartupPort,
			RolledBack:    result.RolledBack,
			Cancelled:     status == "cancelled",
		})
	}()

	return nil
}

// deployStatus 把部署结果映射成历史记录里的状态。
//
// **取消是单独一种状态**，不能记成 failed ——
// 用户按了取消不是部署出错，历史列表里一片红色看着吓人。
// 前端也靠这个状态区分「部署已取消」和「部署失败」。
func deployStatus(result deploy.Result) string {
	if result.OK {
		return "success"
	}
	if strings.Contains(result.Err, "取消") {
		return "cancelled"
	}
	if result.RolledBack {
		// 失败但已经自动回滚了 —— 线上跑的是旧版本，单独标一种状态。
		return "rolledback"
	}
	return "failed"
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

// AckTaskbarResult 用户已经看到窗口了 —— 停掉任务栏闪烁。
//
// 前端在窗口拿到焦点、重新可见、或用户有任何键鼠操作时调用。
// 后台轮询 GetForegroundWindow 只是兜底，实机上并不可靠。幂等。
func (a *App) AckTaskbarResult() error {
	return wintask.Ack(windowClassName)
}

// ListJarVersions 列出某个应用在远端的历史 jar 版本（新的在前）。
//
// 回滚界面的数据源。远端没有历史目录或一个版本都没有时返回空切片，
// 前端据此提示「还没有可回滚的版本」。
func (a *App) ListJarVersions(appID int) ([]deploy.JarVersion, error) {
	st, err := a.requireStore()
	if err != nil {
		return nil, err
	}
	ap, err := st.GetApp(appID)
	if err != nil {
		return nil, err
	}
	dir := deploy.RemoteDir(ap)
	if dir == "" {
		return nil, fmt.Errorf("未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}
	srv, auth, err := st.GetServer(ap.ServerID)
	if err != nil {
		return nil, err
	}

	known, has := st.GetHostKey(srv.IP, srv.Port)
	check := func(fp string) error {
		if has && fp != known {
			return fmt.Errorf("主机密钥指纹不一致：已记录 %s，本次 %s。", known, fp)
		}
		return nil
	}

	conn, _, err := sshx.Dial(srv.IP, srv.Port, srv.Username, sshAuth(srv.AuthType, auth), 15*time.Second, check)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	jarBase := filepath.Base(strings.TrimSpace(ap.JarName))
	return deploy.ListRemoteJarVersions(conn, dir, jarBase)
}

// ─── 远端日志与状态 ──────────────────────────────────────────────────────────

// dialApp 连到某个应用所在的服务器。
//
// 远端日志/状态这类只读操作都要先建连接 —— 建完必须由调用方 Close。
func (a *App) dialApp(appID int) (*sshx.Conn, store.App, error) {
	st, err := a.requireStore()
	if err != nil {
		return nil, store.App{}, err
	}
	ap, err := st.GetApp(appID)
	if err != nil {
		return nil, store.App{}, err
	}
	srv, auth, err := st.GetServer(ap.ServerID)
	if err != nil {
		return nil, store.App{}, err
	}
	known, has := st.GetHostKey(srv.IP, srv.Port)
	check := func(fp string) error {
		if has && fp != known {
			return fmt.Errorf("主机密钥指纹不一致：已记录 %s，本次 %s。\n可能存在中间人攻击，或服务器已重装。\n如确认无误，请到「设置 → 主机密钥」删除记录后重试。", known, fp)
		}
		return nil
	}
	conn, _, err := sshx.Dial(srv.IP, srv.Port, srv.Username, sshAuth(srv.AuthType, auth), 15*time.Second, check)
	if err != nil {
		return nil, ap, err
	}
	return conn, ap, nil
}

// ListRemoteLogs 列出远端部署目录下的日志文件。
//
// 用户的典型结构是 <部署目录>/logs/industry-error.log、industry-success.log，
// 下面还有一层 bak/。这里都扫出来，并且标好哪个是错误日志、哪个是成功日志。
func (a *App) ListRemoteLogs(appID int) ([]deploy.RemoteLogFile, error) {
	conn, ap, err := a.dialApp(appID)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	dir := deploy.RemoteDir(ap)
	if dir == "" {
		return nil, fmt.Errorf("未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}
	return deploy.ListRemoteLogFiles(conn, dir)
}

// ReadRemoteLog 读远端日志文件的尾部内容。
//
// maxBytes 传 0 用后端默认（200 KB 尾部）。
func (a *App) ReadRemoteLog(appID int, relPath string, maxBytes int64) (deploy.RemoteLogContent, error) {
	conn, ap, err := a.dialApp(appID)
	if err != nil {
		return deploy.RemoteLogContent{}, err
	}
	defer conn.Close()

	dir := deploy.RemoteDir(ap)
	if dir == "" {
		return deploy.RemoteLogContent{}, fmt.Errorf("未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}
	return deploy.ReadRemoteLogTail(conn, dir, relPath, maxBytes)
}

// DownloadRemoteLog 把远端日志下载到本地。
//
// 走系统「另存为」对话框，用户自己决定存到哪；返回落盘路径，
// 用户取消时返回空串。
func (a *App) DownloadRemoteLog(appID int, relPath string) (string, error) {
	if err := deploy.ValidateRemoteRelPath(relPath); err != nil {
		return "", err
	}
	conn, ap, err := a.dialApp(appID)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	dir := deploy.RemoteDir(ap)
	if dir == "" {
		return "", fmt.Errorf("未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}

	name := relPath
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "下载远端日志",
		DefaultFilename: name,
		Filters: []runtime.FileFilter{
			{DisplayName: "文本文件 (*.log)", Pattern: "*.log"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return "", nil // 用户取消了
	}

	if err := deploy.DownloadRemoteLogTo(conn, dir, relPath, path); err != nil {
		return "", err
	}
	return path, nil
}

// RemoteStatus 查远端应用进程的状态（在不在）。
func (a *App) RemoteStatus(appID int) (deploy.RemoteProcessStatus, error) {
	conn, ap, err := a.dialApp(appID)
	if err != nil {
		return deploy.RemoteProcessStatus{}, err
	}
	defer conn.Close()

	dir := deploy.RemoteDir(ap)
	if dir == "" {
		return deploy.RemoteProcessStatus{}, fmt.Errorf("未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}
	return deploy.CheckRemoteProcess(conn, dir, ap.JarName), nil
}

// RemoteFacts 查远端服务器的实况（CPU / 内存 / 磁盘 / Java 版本）。
//
// 手动触发，不轮询 —— 跟「线上进程」那行一个规矩：
// 每次开界面就连一遍服务器既慢又吵。
func (a *App) RemoteFacts(appID int) (deploy.RemoteFacts, error) {
	conn, ap, err := a.dialApp(appID)
	if err != nil {
		return deploy.RemoteFacts{}, err
	}
	defer conn.Close()

	dir := deploy.RemoteDir(ap)
	if dir == "" {
		return deploy.RemoteFacts{}, fmt.Errorf("未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}
	facts, _, err := deploy.CollectRemoteFacts(context.Background(), conn, dir, ap.ProbePort)
	return facts, err
}

// RemotePortCheck 查某个端口在远端有没有被占用。
func (a *App) RemotePortCheck(appID int, port int) (deploy.PortCheck, error) {
	conn, ap, err := a.dialApp(appID)
	if err != nil {
		return deploy.PortCheck{}, err
	}
	defer conn.Close()

	if port <= 0 || port > 65535 {
		return deploy.PortCheck{}, fmt.Errorf("端口号不合法：%d", port)
	}
	dir := deploy.RemoteDir(ap)
	if dir == "" {
		return deploy.PortCheck{}, fmt.Errorf("未配置远端部署目录，请先在应用配置里填写「远端部署目录」")
	}
	_, pc, err := deploy.CollectRemoteFacts(context.Background(), conn, dir, port)
	return pc, err
}

// ─── 辅助 ────────────────────────────────────────────────────────────────────

// sshAuth 把库里存的认证凭据转成 sshx 要的形状。
//
// **只给一种方式** —— 用哪种由服务器配置说了算。
// 密码和私钥一起递上去的话，服务器可能挑到用户没打算用的那种，
// 报出来的错（"认证失败"）更难猜。
func sshAuth(authType string, a store.ServerAuth) sshx.Auth {
	switch authType {
	case store.AuthTypeKey:
		return sshx.Auth{PrivateKey: a.PrivateKey, Passphrase: a.Passphrase}
	case store.AuthTypePassword:
		return sshx.Auth{Password: a.Password}
	default:
		// 没指定（测试连接时前端只填了一种）：有私钥用私钥，否则用密码。
		if a.HasKey() {
			return sshx.Auth{PrivateKey: a.PrivateKey, Passphrase: a.Passphrase}
		}
		return sshx.Auth{Password: a.Password}
	}
}

// PickPrivateKeyFile 弹文件对话框选一个私钥文件，把内容读回来。
//
// 只返回内容，不返回路径 —— 前端拿到的就是可以粘进输入框的私钥正文。
// 用户取消时返回空串。
func (a *App) PickPrivateKeyFile() (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("后端未就绪")
	}
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择 SSH 私钥文件",
		Filters: []runtime.FileFilter{
			{DisplayName: "私钥文件 (*.pem;*.key;id_*;*.pub)", Pattern: "*.pem;*.key;id_*;*.pub"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return "", nil // 用户取消了
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取私钥文件失败: %w", err)
	}
	return string(data), nil
}

// ShowMainWindow 把主窗口叫到前台（托盘图标用）。
//
// 窗口被收进托盘后，用户点托盘图标要能把它叫回来 ——
// 这时窗口是隐藏的，ShowWindow(SW_SHOW) 那一路（单实例里）在
// 隐藏状态下也能把窗口显示出来。
func (a *App) ShowMainWindow() {
	if a.ctx == nil {
		return
	}
	runtime.WindowUnminimise(a.ctx)
	runtime.WindowShow(a.ctx)
}

// OpenHistoryFromTray 打开部署历史弹窗（托盘菜单用）。
func (a *App) OpenHistoryFromTray() {
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, "ui:open-history", map[string]any{})
}

// DeployRunning 当前有没有部署在跑。
func (a *App) DeployRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running
}

// QuitFromTray 从托盘菜单退出程序。
//
// 部署还在跑的时候要先问一句 —— 静默杀掉正在跑的部署，
// 远端会停在中间态，日志也全丢了。
func (a *App) QuitFromTray() {
	if a.DeployRunning() && a.ConfirmCloseIfRunning() {
		// 用户点了「否」或者按了 Esc → 不退出。
		return
	}
	a.mu.Lock()
	a.quitting = true
	a.mu.Unlock()
	if a.ctx == nil {
		return
	}
	runtime.Quit(a.ctx)
}

// SaveLogFile 把日志另存为文件（导出用）。
//
// 走系统的「另存为」对话框，用户自己决定存到哪、叫什么。
// 返回空串表示用户取消了。
func (a *App) SaveLogFile(content string) (string, error) {
	name := fmt.Sprintf("deploy-log-%s.txt", time.Now().Format("20060102-150405"))
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "导出部署日志",
		DefaultFilename: name,
		Filters: []runtime.FileFilter{
			{DisplayName: "文本文件 (*.txt)", Pattern: "*.txt"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return "", nil // 用户取消了
	}
	// 记事本之类的老程序认 UTF-8 BOM，Excel 打开也不会乱码。
	if !strings.HasPrefix(content, "\ufeff") {
		content = "\ufeff" + content
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("写日志文件失败: %w", err)
	}
	return path, nil
}

// taskStateFor 把部署状态映射成"要不要闪任务栏"。
//
// 取消不算失败 —— 不闪（StateIdle）。
// 成功和失败都只是闪，不再换图标。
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
