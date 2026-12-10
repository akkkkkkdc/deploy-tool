// Package store 负责本地 SQLite 存储。
//
// 兼容策略：数据库文件路径与表结构沿用旧版（%APPDATA%\deploy-tool\data\deploy_tool.db），
// 因此旧版的服务器 / 应用 / 部署历史可以直接带过来，无需手工导入。
// 新增字段一律通过 ALTER TABLE 追加，不破坏既有数据。
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"deploytool/internal/secrets"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动，无需 cgo / 外部 DLL
)

// ─── 数据模型 ────────────────────────────────────────────────────────────────

// 服务器的认证方式。
const (
	// AuthTypePassword 密码认证（老行为，默认值）。
	AuthTypePassword = "password"
	// AuthTypeKey 私钥认证。
	AuthTypeKey = "key"
)

// Server 一台服务器。密码不会出现在返回给前端的结构里，只给出一个布尔标记。
type Server struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	IP          string `json:"ip"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	ServerPath  string `json:"serverPath"`
	Remark      string `json:"remark"`
	Group       string `json:"group"`
	HasPassword bool   `json:"hasPassword"`
	// AuthType 认证方式：password / key。
	AuthType string `json:"authType"`
	// HasPrivateKey 是否已经存了私钥（只给标记，不给私钥正文）。
	HasPrivateKey bool `json:"hasPrivateKey"`
}

// ServerAuth 一台服务器的认证凭据。
//
// **仅后端内部使用** —— 私钥正文与口令绝不能出现在任何返回给前端的结构里。
// json 标签只是为了前端能把它当入参传进来。
type ServerAuth struct {
	// Password 密码明文。
	Password string `json:"password"`
	// PrivateKey 私钥正文（PEM / OpenSSH 格式）。
	PrivateKey string `json:"privateKey"`
	// Passphrase 私钥口令。
	Passphrase string `json:"passphrase"`
}

// HasKey 配了私钥没有。
func (a ServerAuth) HasKey() bool {
	return strings.TrimSpace(a.PrivateKey) != ""
}

// Empty 什么凭据都没有。
func (a ServerAuth) Empty() bool {
	return !a.HasKey() && strings.TrimSpace(a.Password) == ""
}

// App 一个可部署的应用。
type App struct {
	ID               int    `json:"id"`
	ServerID         int    `json:"serverId"`
	Name             string `json:"name"`
	JarName          string `json:"jarName"`
	ShName           string `json:"shName"`
	ShPath           string `json:"shPath"`
	ScriptArgs       string `json:"scriptArgs"`
	MavenModule      string `json:"mavenModule"`
	LocalProjectPath string `json:"localProjectPath"`
	// Branch 打包时用的分支（留空 = 就地用当前目录）。
	//
	// 填的分支和当前分支不一样时，部署会先把该分支的**已提交内容**导出到
	// 临时目录再打包 —— 不切分支、不 stash、不动用户的工作目录。
	Branch string `json:"branch"`
	// ServerPath 是**这个应用**在远端服务器上的部署目录（Jar 传到这里）。
	// 旧模型把它放在服务器上，一台机器跑多个应用时表达不了，已下沉到应用。
	ServerPath string `json:"serverPath"`
	// ProbeEnabled 部署后是否做启动探活（等应用真正起来）。
	ProbeEnabled bool `json:"probeEnabled"`
	// ProbeURL 健康检查地址（可选）。留空则只用进程探活。
	ProbeURL string `json:"probeUrl"`
	// ProbeLog 启动日志文件名（可选，相对远端部署目录）。
	// 填了就能从日志里读出精确的启动耗时与失败原因。
	ProbeLog string `json:"probeLog"`
	// ProbePort 服务端口（可选）。
	// 填了探活就优先按「这个端口有没有开始监听」判定就绪；
	// 不填则自动从日志声明或进程持有的监听 socket 里找。
	ProbePort int `json:"probePort"`
	// ProbeTimeoutSec 探活的时间预算（秒）。0 = 用默认的 180 秒。
	//
	// 探活按**时间预算**而不是次数轮询（间隔前密后疏），所以这个值决定
	// 「最多等多久」。启动特别慢的应用（Spring Boot 大项目两分钟很常见）
	// 可以单独调大。
	ProbeTimeoutSec int    `json:"probeTimeoutSec"`
	ServerName      string `json:"serverName"`
	IP              string `json:"ip"`
	Port            int    `json:"port"`
	Username        string `json:"username"`
}

// Settings 全局设置。
type Settings struct {
	JDKHome    string `json:"jdkHome"`
	MavenHome  string `json:"mavenHome"`
	MavenRepo  string `json:"mavenRepo"`
	MavenRealm string `json:"mavenRealm"`

	// ── Maven 构建开关 ──────────────────────────────────────────────────
	//
	// 默认值见 mavenDefaults —— **不能**一律当 false：
	// settings 是 key-value 表，老用户库里没有这几个键。
	MavenIncremental bool `json:"mavenIncremental"` // 增量构建：跳过 clean（默认关）
	MavenBatch       bool `json:"mavenBatch"`       // -B：去掉 ANSI 颜色与进度条（默认开）
	// MavenSkipTestCompile 用 -Dmaven.test.skip=true 取代 -DskipTests：
	// 连测试源码都不编译。**默认关** —— 它和 -DskipTests 并不等价：
	// 工程里只要有 maven-jar-plugin 的 test-jar goal，或某个模块只有测试代码，
	// target/test-classes 不存在就会让构建失败（Directory not found）。
	MavenSkipTestCompile bool `json:"mavenSkipTestCompile"`
	MavenOffline         bool `json:"mavenOffline"`  // -o：离线，快但缺依赖会直接失败（默认关）
	MavenParallel        bool `json:"mavenParallel"` // -T 1C：多模块并行（默认关）

	// AutoRollback 部署失败时自动把远端换回备份版本（默认关）。
	//
	// **默认关是有意的**：这个开关一动就改线上 jar 并重启进程，
	// 必须由用户自己决定要不要。打开之后的语义见 internal/deploy/autorollback.go。
	AutoRollback bool `json:"autoRollback"`

	// BuildInPlace 打包时是不是**就地**在用户的工作目录里跑 Maven（默认开）。
	//
	// 用户 12-10 明确要求：用的是本地分支就别再复制一份工作目录 ——
	// 复制一遍几百 MB纯属浪费时间，而且产物跟就地打包完全一样。
	//
	// 关掉它就回到旧行为：把工作目录复制到临时副本再打包，
	// 好处是**不碰用户的工作目录**（不会跟 IDE 抢同一个 target/，
	// 也不会把 IDE 刚编出来的 class clean 掉）。
	//
	// 跨分支打包（选了别的分支）不受这个开关影响 ——
	// 那种情况必须导出到临时目录，否则打出来的是当前分支的包。
	BuildInPlace bool `json:"buildInPlace"`
}

// mavenDefaults Maven 构建开关的默认值。
//
// 读不到键时用它 —— 老用户库里没有这些键，一律当 false 会让
// 「批处理模式」「跳过测试编译」这两个本该默认开的优化悄悄失效。
var mavenDefaults = map[string]bool{
	"maven_incremental":       false,
	"maven_batch":             true,
	"maven_skip_test_compile": false,
	"maven_offline":           false,
	"maven_parallel":          false,
}

// buildDefaults 打包方式的默认值。
//
// 默认 true = 就地打包 —— 用户 12-10 的原话：
// 「我就用的本地分支……这不是浪费时间吗，直接打包啊干嘛要复制」。
var buildDefaults = map[string]bool{
	"build_in_place": true,
}

// boolDefault 某个布尔开关的默认值（读不到键时用它）。
func boolDefault(key string) bool {
	if v, ok := mavenDefaults[key]; ok {
		return v
	}
	if v, ok := buildDefaults[key]; ok {
		return v
	}
	return false
}

// HistoryItem 一条部署历史。
type HistoryItem struct {
	ID       int    `json:"id"`
	AppID    int    `json:"appId"`
	AppName  string `json:"appName"`
	JarName  string `json:"jarName"`
	ServerIP string `json:"serverIp"`
	Status   string `json:"status"`
	// DeployedAt 部署完成时间，**已转成本地时区**。
	// 库里存的是 UTC（SQLite CURRENT_TIMESTAMP 就是 UTC），
	// 直接显示会比真实时间早 8 小时。
	DeployedAt string `json:"deployedAt"`
	// DurationMs 从点击「部署」到结束的总耗时（毫秒）。
	DurationMs int64 `json:"durationMs"`
	// StartupMs 从启动脚本执行完到探活确认应用起来（毫秒）。
	// 没有探活或探活未通过时为 0。
	StartupMs int64 `json:"startupMs"`
}

// HostKey 记录一台服务器的主机密钥指纹（TOFU 信任模型）。
type HostKey struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Fingerprint string `json:"fingerprint"`
	KeyType     string `json:"keyType"`
	AddedAt     string `json:"addedAt"`
}

// Group 一个服务器分组，对应侧边栏里的一个「文件夹」。
//
// 分组可以先建后用（空的分组也保留），所以光靠 servers.group_name 统计不出来，
// 需要一张独立的表。
type Group struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	SortOrder   int    `json:"sortOrder"`
	ServerCount int    `json:"serverCount"`
}

// ─── Store ───────────────────────────────────────────────────────────────────

// Store 封装数据库句柄。
type Store struct {
	db   *sql.DB
	path string
}

// DataDir 返回数据目录，与旧版保持一致，保证升级后自动接管原有数据。
func DataDir() string {
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("APPDATA")
		if base == "" {
			base = filepath.Join(homeDir(), "AppData", "Roaming")
		}
		return filepath.Join(base, "deploy-tool", "data")
	case "darwin":
		return filepath.Join(homeDir(), "Library", "Application Support", "deploy-tool", "data")
	default:
		base := os.Getenv("XDG_DATA_HOME")
		if base == "" {
			base = filepath.Join(homeDir(), ".local", "share")
		}
		return filepath.Join(base, "deploy-tool", "data")
	}
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// DBPath 返回数据库文件完整路径。
func DBPath() string {
	return filepath.Join(DataDir(), "deploy_tool.db")
}

// Open 打开（或创建）数据库并完成结构迁移。
func Open() (*Store, error) {
	dir := DataDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	path := filepath.Join(dir, "deploy_tool.db")

	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	// SQLite 单写者模型：限制连接数，避免 WAL 下的写锁竞争
	db.SetMaxOpenConns(1)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}

	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// Path 返回数据库文件路径。
func (s *Store) Path() string { return s.path }

// ─── 结构迁移 ────────────────────────────────────────────────────────────────

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS servers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			ip TEXT NOT NULL,
			port INTEGER DEFAULT 22,
			username TEXT NOT NULL,
			password_encrypted TEXT NOT NULL,
			server_path TEXT NOT NULL,
			remark TEXT DEFAULT '',
			group_name TEXT DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS apps (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			server_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			jar_name TEXT NOT NULL,
			sh_name TEXT NOT NULL,
			sh_path TEXT DEFAULT '',
			maven_module TEXT DEFAULT '',
			local_project_path TEXT DEFAULT '',
			branch TEXT DEFAULT '',
			script_args TEXT DEFAULT 'restart',
			server_path TEXT DEFAULT '',
			probe_enabled INTEGER DEFAULT 1,
			probe_url TEXT DEFAULT '',
			probe_log TEXT DEFAULT '',
			probe_port INTEGER DEFAULT 0,
			probe_timeout_sec INTEGER DEFAULT 0,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (server_id) REFERENCES servers(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS deploy_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			app_id INTEGER,
			app_name TEXT,
			jar_name TEXT,
			server_ip TEXT,
			status TEXT,
			deployed_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			duration_ms INTEGER DEFAULT 0,
			startup_ms INTEGER DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS host_keys (
			host TEXT NOT NULL,
			port INTEGER NOT NULL,
			fingerprint TEXT NOT NULL,
			key_type TEXT NOT NULL DEFAULT '',
			added_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (host, port)
		)`,
		`CREATE TABLE IF NOT EXISTS server_groups (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			sort_order INTEGER DEFAULT 0,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("初始化表结构失败: %w", err)
		}
	}

	// 旧库可能缺列，逐个补齐
	type colSpec struct{ table, column, decl string }
	cols := []colSpec{
		{"servers", "port", "INTEGER DEFAULT 22"},
		{"servers", "remark", "TEXT DEFAULT ''"},
		{"servers", "group_name", "TEXT DEFAULT ''"},
		{"servers", "auth_type", "TEXT DEFAULT 'password'"},
		{"servers", "private_key_encrypted", "TEXT DEFAULT ''"},
		{"servers", "key_passphrase_encrypted", "TEXT DEFAULT ''"},
		{"apps", "sh_path", "TEXT DEFAULT ''"},
		{"apps", "script_args", "TEXT DEFAULT 'restart'"},
		{"apps", "maven_module", "TEXT DEFAULT ''"},
		{"apps", "local_project_path", "TEXT DEFAULT ''"},
		{"apps", "branch", "TEXT DEFAULT ''"},
		{"apps", "server_path", "TEXT DEFAULT ''"},
		{"apps", "probe_enabled", "INTEGER DEFAULT 1"},
		{"apps", "probe_url", "TEXT DEFAULT ''"},
		{"apps", "probe_log", "TEXT DEFAULT ''"},
		{"apps", "probe_port", "INTEGER DEFAULT 0"},
		{"apps", "probe_timeout_sec", "INTEGER DEFAULT 0"},
		{"deploy_history", "duration_ms", "INTEGER DEFAULT 0"},
		{"deploy_history", "startup_ms", "INTEGER DEFAULT 0"},
	}
	for _, c := range cols {
		has, err := s.hasColumn(c.table, c.column)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		q := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", c.table, c.column, c.decl)
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("为 %s 追加列 %s 失败: %w", c.table, c.column, err)
		}
	}

	if err := s.migrateAppServerPath(); err != nil {
		return err
	}
	if err := s.migrateMavenRealm(); err != nil {
		return err
	}
	return s.migratePasswords()
}

// migrationAppServerPath 标记「远端部署目录下沉到应用」这次迁移是否已执行过。
const migrationAppServerPath = "migration.app_server_path.v1"

// migrateAppServerPath 把「服务器项目路径」下沉到应用。
//
// 旧模型把远端部署目录存在 servers.server_path 上，但一台服务器往往跑多个应用，
// 各自部署到不同目录，放服务器上根本表达不了。新模型改为每个应用自带 server_path。
//
// 这里做一次性回填：应用自己没有填就继承它所在服务器的历史值，之后用户可以在
// 应用里改成各自不同的目录。回填只执行一次（settings 里记标记），否则用户主动
// 清空某个应用的目录后，下次启动又会被填回去。
func (s *Store) migrateAppServerPath() error {
	var done string
	_ = s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, migrationAppServerPath).Scan(&done)
	if done == "1" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE apps
		SET server_path = (SELECT s.server_path FROM servers s WHERE s.id = apps.server_id)
		WHERE COALESCE(server_path,'') = ''
		  AND COALESCE((SELECT s.server_path FROM servers s WHERE s.id = apps.server_id),'') <> ''`)
	if err != nil {
		return fmt.Errorf("迁移远端部署目录失败: %w", err)
	}
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO settings (key, value) VALUES (?, '1')`, migrationAppServerPath); err != nil {
		return fmt.Errorf("写入迁移标记失败: %w", err)
	}
	return nil
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, fmt.Errorf("读取 %s 表结构失败: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   sql.NullString
			notNull sql.NullInt64
			dflt    sql.NullString
			pk      sql.NullInt64
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// migratePasswords 把旧版 Fernet 密文升级为 DPAPI 密文。
// 升级是幂等的：只有解密成功且重新加密成功才会写回，失败则保持原样。
func (s *Store) migratePasswords() error {
	rows, err := s.db.Query(`SELECT id, password_encrypted FROM servers`)
	if err != nil {
		return fmt.Errorf("读取服务器密码失败: %w", err)
	}
	type pending struct {
		id   int
		blob string
	}
	var todo []pending
	for rows.Next() {
		var id int
		var blob string
		if err := rows.Scan(&id, &blob); err != nil {
			rows.Close()
			return err
		}
		if blob == "" || strings.HasPrefix(blob, secrets.DPAPIPrefix) {
			continue
		}
		todo = append(todo, pending{id: id, blob: blob})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(todo) == 0 {
		return nil
	}
	// 确实要改写密文了，先留一份可回退的快照
	if err := s.backupBeforePasswordUpgrade(); err != nil {
		return err
	}

	for _, p := range todo {
		plain, _, err := secrets.DecryptAny(p.blob)
		if err != nil {
			// 旧密文无法解密（可能本来就是乱码），原样保留，不阻塞启动
			continue
		}
		enc, err := secrets.Protect(plain)
		if err != nil {
			continue
		}
		if _, err := s.db.Exec(`UPDATE servers SET password_encrypted=? WHERE id=?`, enc, p.id); err != nil {
			return fmt.Errorf("升级密码密文失败: %w", err)
		}
	}
	return nil
}

// backupBeforePasswordUpgrade 在改写密码密文之前打一份完整快照。
//
// 改写是不可逆的：旧版 PyQt6 只认 Fernet 密文，改成 DPAPI 后它就读不出密码了。
// 出问题可以拿这份备份还原（把 .v1.bak 拷回 deploy_tool.db 即可）。
//
// 用 VACUUM INTO 而不是文件拷贝：数据库跑在 WAL 模式，未合并的数据还在 -wal
// 文件里，直接拷 .db 会拿到不完整的快照。备份已存在时不覆盖。
func (s *Store) backupBeforePasswordUpgrade() error {
	dest := s.path + ".v1.bak"
	if _, err := os.Stat(dest); err == nil {
		return nil
	}
	if _, err := s.db.Exec(`VACUUM INTO ?`, dest); err != nil {
		return fmt.Errorf("备份数据库失败: %w", err)
	}
	return nil
}

// ─── 服务器 CRUD ─────────────────────────────────────────────────────────────

// ListServers 返回全部服务器（不含密码明文，也不含私钥正文）。
func (s *Store) ListServers() ([]Server, error) {
	rows, err := s.db.Query(`SELECT id, name, ip, port, username, server_path, remark,
		COALESCE(group_name,''), CASE WHEN password_encrypted IS NULL OR password_encrypted='' THEN 0 ELSE 1 END,
		COALESCE(auth_type,'password'),
		CASE WHEN private_key_encrypted IS NULL OR private_key_encrypted='' THEN 0 ELSE 1 END
		FROM servers ORDER BY COALESCE(group_name,''), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Server{}
	for rows.Next() {
		var v Server
		if err := rows.Scan(&v.ID, &v.Name, &v.IP, &v.Port, &v.Username,
			&v.ServerPath, &v.Remark, &v.Group, &v.HasPassword, &v.AuthType, &v.HasPrivateKey); err != nil {
			return nil, err
		}
		if v.AuthType == "" {
			v.AuthType = AuthTypePassword
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetServer 返回服务器及其认证凭据（仅后端内部使用）。
func (s *Store) GetServer(id int) (Server, ServerAuth, error) {
	var v Server
	var pwBlob, keyBlob, passBlob string
	err := s.db.QueryRow(`SELECT id, name, ip, port, username, server_path, remark,
		COALESCE(group_name,''), password_encrypted,
		COALESCE(private_key_encrypted,''), COALESCE(key_passphrase_encrypted,''),
		COALESCE(auth_type,'password')
		FROM servers WHERE id=?`, id).
		Scan(&v.ID, &v.Name, &v.IP, &v.Port, &v.Username, &v.ServerPath, &v.Remark, &v.Group,
			&pwBlob, &keyBlob, &passBlob, &v.AuthType)
	if err != nil {
		return v, ServerAuth{}, err
	}
	if v.AuthType == "" {
		v.AuthType = AuthTypePassword
	}
	auth := ServerAuth{}
	if pwBlob != "" {
		if p, _, e := secrets.DecryptAny(pwBlob); e == nil {
			auth.Password = p
		}
	}
	if keyBlob != "" {
		if p, _, e := secrets.DecryptAny(keyBlob); e == nil {
			auth.PrivateKey = p
		}
	}
	if passBlob != "" {
		if p, _, e := secrets.DecryptAny(passBlob); e == nil {
			auth.Passphrase = p
		}
	}
	return v, auth, nil
}

// SaveServer 新增或更新服务器。
//
// auth 里的密码 / 私钥 / 口令都留空表示保持原值不变。
//
// 注意：servers.server_path 已经下沉到应用（apps.server_path），
// 这里刻意不再改写它 —— 旧值保留下来，作为「新建应用时预填远端部署目录」的默认值。
func (s *Store) SaveServer(v Server, auth ServerAuth) (int, error) {
	group := strings.TrimSpace(v.Group)
	port := v.Port
	if port <= 0 {
		port = 22
	}
	authType := strings.TrimSpace(v.AuthType)
	if authType == "" {
		authType = AuthTypePassword
	}
	if authType != AuthTypePassword && authType != AuthTypeKey {
		return 0, fmt.Errorf("未知的认证方式：%s", authType)
	}
	// 分组名也要登记进分组表，否则分组列表里看不到它
	s.ensureGroup(group)

	// 私钥与口令用 DPAPI 加密，和密码一样只对本机当前账户可解。
	// 空值 = 不修改。
	var keyBlob, passBlob string
	if strings.TrimSpace(auth.PrivateKey) != "" {
		enc, err := secrets.Protect(auth.PrivateKey)
		if err != nil {
			return 0, fmt.Errorf("私钥加密失败: %w", err)
		}
		keyBlob = enc
	}
	if strings.TrimSpace(auth.Passphrase) != "" {
		enc, err := secrets.Protect(auth.Passphrase)
		if err != nil {
			return 0, fmt.Errorf("私钥口令加密失败: %w", err)
		}
		passBlob = enc
	}
	var pwBlob string
	if auth.Password != "" {
		enc, err := secrets.Protect(auth.Password)
		if err != nil {
			return 0, fmt.Errorf("密码加密失败: %w", err)
		}
		pwBlob = enc
	}

	if v.ID > 0 {
		q := `UPDATE servers SET name=?, ip=?, port=?, username=?, remark=?, group_name=?, auth_type=?`
		args := []any{v.Name, v.IP, port, v.Username, v.Remark, group, authType}
		if pwBlob != "" {
			q += `, password_encrypted=?`
			args = append(args, pwBlob)
		}
		if keyBlob != "" {
			q += `, private_key_encrypted=?`
			args = append(args, keyBlob)
		}
		if passBlob != "" {
			q += `, key_passphrase_encrypted=?`
			args = append(args, passBlob)
		}
		// 切换认证方式时把另一种凭据清掉 ——
		// 留着旧密码又换成私钥认证的话，界面上「已设置密码」还亮着，
		// 用户会以为两种都能用。
		if authType == AuthTypeKey && keyBlob != "" {
			q += `, password_encrypted=''`
		}
		if authType == AuthTypePassword && pwBlob != "" {
			q += `, private_key_encrypted='', key_passphrase_encrypted=''`
		}
		q += ` WHERE id=?`
		args = append(args, v.ID)
		if _, err := s.db.Exec(q, args...); err != nil {
			return 0, err
		}
		return v.ID, nil
	}

	// 新增：至少要有一种凭据。
	if pwBlob == "" && keyBlob == "" {
		return 0, fmt.Errorf("新增服务器必须填写密码或私钥")
	}
	res, err := s.db.Exec(`INSERT INTO servers (name, ip, port, username, password_encrypted,
		private_key_encrypted, key_passphrase_encrypted, server_path, remark, group_name, auth_type)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		v.Name, v.IP, port, v.Username, pwBlob, keyBlob, passBlob, v.ServerPath, v.Remark, group, authType)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return int(id), nil
}

// GetServerPassword 解密并返回某台服务器的密码明文。
//
// 只用于本机「编辑服务器」弹窗里回显密码 —— 旧版 PyQt6 就是这么做的（编辑时把
// 密码填进输入框，可点「显示」查看）。DPAPI 密文与当前登录账户绑定，明文不会落盘。
func (s *Store) GetServerPassword(id int) (string, error) {
	var blob string
	err := s.db.QueryRow(`SELECT COALESCE(password_encrypted,'') FROM servers WHERE id=?`, id).Scan(&blob)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", fmt.Errorf("服务器不存在")
		}
		return "", err
	}
	if blob == "" {
		return "", nil
	}
	pw, err := secrets.Unprotect(blob)
	if err != nil {
		return "", fmt.Errorf("解密密码失败: %w", err)
	}
	return pw, nil
}

// DeleteServer 删除服务器及其下所有应用。
func (s *Store) DeleteServer(id int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM apps WHERE server_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM servers WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ─── 应用 CRUD ───────────────────────────────────────────────────────────────

// ListApps 返回全部应用（联表带出服务器信息）。
func (s *Store) ListApps() ([]App, error) {
	rows, err := s.db.Query(`SELECT a.id, a.server_id, a.name, a.jar_name, a.sh_name,
		COALESCE(a.sh_path,''), COALESCE(a.maven_module,''), COALESCE(a.local_project_path,''),
		COALESCE(a.branch,''),
		COALESCE(a.script_args,'restart'), COALESCE(a.server_path,''),
		COALESCE(a.probe_enabled,1), COALESCE(a.probe_url,''), COALESCE(a.probe_log,''), COALESCE(a.probe_port,0),
		COALESCE(a.probe_timeout_sec,0),
		s.name, s.ip, s.port, s.username
		FROM apps a JOIN servers s ON a.server_id = s.id ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []App{}
	for rows.Next() {
		var v App
		if err := rows.Scan(&v.ID, &v.ServerID, &v.Name, &v.JarName, &v.ShName,
			&v.ShPath, &v.MavenModule, &v.LocalProjectPath, &v.Branch,
			&v.ScriptArgs, &v.ServerPath,
			&v.ProbeEnabled, &v.ProbeURL, &v.ProbeLog, &v.ProbePort, &v.ProbeTimeoutSec,
			&v.ServerName, &v.IP, &v.Port, &v.Username); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetApp 返回单个应用。
func (s *Store) GetApp(id int) (App, error) {
	var v App
	err := s.db.QueryRow(`SELECT a.id, a.server_id, a.name, a.jar_name, a.sh_name,
		COALESCE(a.sh_path,''), COALESCE(a.maven_module,''), COALESCE(a.local_project_path,''),
		COALESCE(a.branch,''),
		COALESCE(a.script_args,'restart'), COALESCE(a.server_path,''),
		COALESCE(a.probe_enabled,1), COALESCE(a.probe_url,''), COALESCE(a.probe_log,''), COALESCE(a.probe_port,0),
		COALESCE(a.probe_timeout_sec,0),
		s.name, s.ip, s.port, s.username
		FROM apps a JOIN servers s ON a.server_id = s.id WHERE a.id=?`, id).
		Scan(&v.ID, &v.ServerID, &v.Name, &v.JarName, &v.ShName,
			&v.ShPath, &v.MavenModule, &v.LocalProjectPath, &v.Branch,
			&v.ScriptArgs, &v.ServerPath,
			&v.ProbeEnabled, &v.ProbeURL, &v.ProbeLog, &v.ProbePort, &v.ProbeTimeoutSec,
			&v.ServerName, &v.IP, &v.Port, &v.Username)
	return v, err
}

// SaveApp 新增或更新应用。
func (s *Store) SaveApp(a App) (int, error) {
	args := []string{a.ShPath, a.ScriptArgs, a.MavenModule, a.LocalProjectPath, a.ServerPath, a.Branch}
	if a.ScriptArgs == "" {
		args[1] = "restart"
	}
	probe := 0
	if a.ProbeEnabled {
		probe = 1
	}
	if a.ID > 0 {
		_, err := s.db.Exec(`UPDATE apps SET server_id=?, name=?, jar_name=?, sh_name=?,
			sh_path=?, script_args=?, maven_module=?, local_project_path=?, server_path=?,
			branch=?, probe_enabled=?, probe_url=?, probe_log=?, probe_port=?, probe_timeout_sec=? WHERE id=?`,
			a.ServerID, a.Name, a.JarName, a.ShName,
			args[0], args[1], args[2], args[3], args[4], args[5],
			probe, a.ProbeURL, a.ProbeLog, a.ProbePort, a.ProbeTimeoutSec, a.ID)
		return a.ID, err
	}
	res, err := s.db.Exec(`INSERT INTO apps (server_id, name, jar_name, sh_name, sh_path, script_args, maven_module, local_project_path, server_path, branch, probe_enabled, probe_url, probe_log, probe_port, probe_timeout_sec)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.ServerID, a.Name, a.JarName, a.ShName, args[0], args[1], args[2], args[3], args[4], args[5],
		probe, a.ProbeURL, a.ProbeLog, a.ProbePort, a.ProbeTimeoutSec)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return int(id), nil
}

// SetAppBranch 单独改某个应用打包时用的分支。
//
// 跟 SetAppProbe 一个道理：单独开一个接口，而不是让前端拿整个应用对象回存
// —— 后者会把这个应用其它字段一起覆盖掉，别处刚改过的配置就丢了。
//
// branch 传空串 = 跟随本地当前分支（老行为：直接用当前工作目录打包）。
func (s *Store) SetAppBranch(appID int, branch string) error {
	res, err := s.db.Exec(`UPDATE apps SET branch=? WHERE id=?`, strings.TrimSpace(branch), appID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("应用不存在：%d", appID)
	}
	return nil
}

// SetAppProbe 单独开关某个应用的启动探活。
//
// 单独开一个接口，而不是让前端拿整个应用对象回存 —— 后者会把这个应用
// 其它字段一起覆盖掉，别处刚改过的配置就丢了。
func (s *Store) SetAppProbe(appID int, enabled bool) error {
	v := 0
	if enabled {
		v = 1
	}
	res, err := s.db.Exec(`UPDATE apps SET probe_enabled=? WHERE id=?`, v, appID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("应用不存在：%d", appID)
	}
	return nil
}

// DeleteApp 删除应用。
func (s *Store) DeleteApp(id int) error {
	_, err := s.db.Exec(`DELETE FROM apps WHERE id=?`, id)
	return err
}

// MoveApp 把应用移动到另一台服务器。
func (s *Store) MoveApp(appID, serverID int) error {
	_, err := s.db.Exec(`UPDATE apps SET server_id=? WHERE id=?`, serverID, appID)
	return err
}

// ─── 设置 ────────────────────────────────────────────────────────────────────

// GetSettings 读取全局设置。
func (s *Store) GetSettings() Settings {
	get := func(k string) string {
		var v string
		_ = s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, k).Scan(&v)
		return v
	}
	// getBool 读一个布尔开关；键不存在或值不合法时退回默认值。
	getBool := func(k string) bool {
		var v string
		if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, k).Scan(&v); err != nil {
			return boolDefault(k)
		}
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		default:
			return boolDefault(k)
		}
	}
	return Settings{
		JDKHome:              get("jdk_home"),
		MavenHome:            get("maven_home"),
		MavenRepo:            get("maven_repo"),
		MavenRealm:           s.getMavenRealm(),
		MavenIncremental:     getBool("maven_incremental"),
		MavenBatch:           getBool("maven_batch"),
		MavenSkipTestCompile: getBool("maven_skip_test_compile"),
		MavenOffline:         getBool("maven_offline"),
		MavenParallel:        getBool("maven_parallel"),
		AutoRollback:         getBool("auto_rollback"),
		BuildInPlace:         getBool("build_in_place"),
	}
}

// getMavenRealm 取出 maven 私服的账号密码（明文）。
//
// 库里存的是 DPAPI 密文（dpapi: 前缀）；历史遗留的明文也认 ——
// 迁移在 migrateMavenRealm 里做，读的时候不该把用户的东西弄丢。
func (s *Store) getMavenRealm() string {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, "maven_realm").Scan(&v); err != nil {
		return ""
	}
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, secrets.DPAPIPrefix) {
		// 旧库里是明文（还没迁移成功），照常返回。
		return v
	}
	plain, err := secrets.Unprotect(v)
	if err != nil {
		// 解不开（换过 Windows 账户等）→ 当成没配，返回空。
		// 宁可让用户重填一次，也不要把一串密文显示在密码框里。
		return ""
	}
	return plain
}

// migrateMavenRealm 把 maven 私服账号密码从明文升级为 DPAPI 密文。
//
// 幂等：已经是 dpapi: 密文的跳过。加密失败就保持原样，不阻塞启动。
func (s *Store) migrateMavenRealm() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, "maven_realm").Scan(&v); err != nil {
		return nil // 还没这个键，没什么可迁移的
	}
	if v == "" || strings.HasPrefix(v, secrets.DPAPIPrefix) {
		return nil
	}
	enc, err := secrets.Protect(v)
	if err != nil {
		// 加密失败就保持明文原样 —— 不能因为加密不了就让程序起不来。
		return nil
	}
	if _, err := s.db.Exec(`UPDATE settings SET value=? WHERE key=?`, enc, "maven_realm"); err != nil {
		return fmt.Errorf("升级 maven 私服密码密文失败: %w", err)
	}
	return nil
}

// SaveSettings 保存全局设置。
func (s *Store) SaveSettings(v Settings) error {
	boolStr := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	// maven 私服的账号密码不能明文落库 —— 跟服务器密码一样用 DPAPI 加密。
	realm := ""
	if strings.TrimSpace(v.MavenRealm) != "" {
		enc, err := secrets.Protect(v.MavenRealm)
		if err != nil {
			return fmt.Errorf("maven 私服密码加密失败: %w", err)
		}
		realm = enc
	}
	pairs := map[string]string{
		"jdk_home":                v.JDKHome,
		"maven_home":              v.MavenHome,
		"maven_repo":              v.MavenRepo,
		"maven_realm":             realm,
		"maven_incremental":       boolStr(v.MavenIncremental),
		"maven_batch":             boolStr(v.MavenBatch),
		"maven_skip_test_compile": boolStr(v.MavenSkipTestCompile),
		"maven_offline":           boolStr(v.MavenOffline),
		"maven_parallel":          boolStr(v.MavenParallel),
		"auto_rollback":           boolStr(v.AutoRollback),
		"build_in_place":          boolStr(v.BuildInPlace),
	}
	for k, val := range pairs {
		if _, err := s.db.Exec(`INSERT OR REPLACE INTO settings (key, value) VALUES (?,?)`, k, val); err != nil {
			return err
		}
	}
	return nil
}

// ─── 部署历史 ────────────────────────────────────────────────────────────────

// HistoryPageSize 部署历史每页条数。
//
// 部署历史只是个"留个底"的辅助功能，不是主工作区 ——
// 每页 10 条、翻着看，比一次性铺 100 条省眼得多。
const HistoryPageSize = 10

// HistoryPage 部署历史的一页。
type HistoryPage struct {
	// Items 本页记录（新的在前）。
	Items []HistoryItem `json:"items"`
	// Total 全部记录条数（用来算总页数）。
	Total int `json:"total"`
	// Page 当前页码，从 1 开始。
	Page int `json:"page"`
	// PageSize 每页条数。
	PageSize int `json:"pageSize"`
}

// HistoryOrder 部署历史的排序方式。
//
// 排序必须在**服务端**做：客户端排序只能排当前这一页（10 条），
// 翻页之后顺序又变了 —— 那不叫排序，叫骗人。
type HistoryOrder string

const (
	// HistoryOrderTimeDesc 按时间倒序（新的在前）—— 默认。
	HistoryOrderTimeDesc HistoryOrder = "time_desc"
	// HistoryOrderTimeAsc 按时间正序（老的在前）。
	HistoryOrderTimeAsc HistoryOrder = "time_asc"
	// HistoryOrderDurationDesc 按总耗时倒序（最慢的在前）。
	HistoryOrderDurationDesc HistoryOrder = "duration_desc"
	// HistoryOrderDurationAsc 按总耗时正序（最快的在前）。
	HistoryOrderDurationAsc HistoryOrder = "duration_asc"
	// HistoryOrderStatus 按状态排序（失败的排前面，方便找问题）。
	HistoryOrderStatus HistoryOrder = "status"
	// HistoryOrderAppName 按应用名排序。
	HistoryOrderAppName HistoryOrder = "app_name"
	// HistoryOrderServerIP 按服务器 IP 排序。
	HistoryOrderServerIP HistoryOrder = "server_ip"
)

// historyOrderSQL 把排序方式映射成 ORDER BY 子句。
//
// 只认白名单里的值 —— ORDER BY 后面拼不进参数化查询，
// 拼字符串就必须是**固定的几句**，不能让调用方塞东西进来。
func historyOrderSQL(order HistoryOrder) string {
	switch order {
	case HistoryOrderTimeAsc:
		return `deployed_at ASC, id ASC`
	case HistoryOrderDurationDesc:
		return `duration_ms DESC, id DESC`
	case HistoryOrderDurationAsc:
		return `duration_ms ASC, id ASC`
	case HistoryOrderStatus:
		return `status ASC, deployed_at DESC, id DESC`
	case HistoryOrderAppName:
		return `app_name ASC, deployed_at DESC, id DESC`
	case HistoryOrderServerIP:
		return `server_ip ASC, deployed_at DESC, id DESC`
	default:
		return `deployed_at DESC, id DESC`
	}
}

// ListHistoryPage 返回部署历史的一页。
//
// 排序固定为 **时间倒序**（新的在前），同一秒内多条时用 id 倒序兜底，
// 保证顺序稳定、翻页不会漏条或重复。
//
// 注意：不能只按 id 倒序 —— id 是写入顺序，正常情况下和时间一致，
// 但老库里可能有手工插入的行（或者时间字段被改过），那时候 id 顺序就不等于时间顺序了。
//
// 翻页用 LIMIT + OFFSET，不是把全部记录读进内存再切片 ——
// 记录多了以后（几千条）后者会明显变慢。
//
// order 传空或非法值时按时间倒序；排序在**全部记录**上做，不是只排当前页。
func (s *Store) ListHistoryPage(page, pageSize int, order HistoryOrder) (HistoryPage, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = HistoryPageSize
	}
	total, err := s.CountHistory()
	if err != nil {
		return HistoryPage{}, err
	}
	rows, err := s.db.Query(`SELECT id, COALESCE(app_id,0), COALESCE(app_name,''), COALESCE(jar_name,''),
		COALESCE(server_ip,''), COALESCE(status,''), COALESCE(deployed_at,''),
		COALESCE(duration_ms,0), COALESCE(startup_ms,0)
		FROM deploy_history ORDER BY `+historyOrderSQL(order)+` LIMIT ? OFFSET ?`,
		pageSize, (page-1)*pageSize)
	if err != nil {
		return HistoryPage{}, err
	}
	defer rows.Close()
	out := []HistoryItem{}
	for rows.Next() {
		var v HistoryItem
		if err := rows.Scan(&v.ID, &v.AppID, &v.AppName, &v.JarName, &v.ServerIP, &v.Status, &v.DeployedAt,
			&v.DurationMs, &v.StartupMs); err != nil {
			return HistoryPage{}, err
		}
		v.DeployedAt = toLocalTime(v.DeployedAt)
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return HistoryPage{}, err
	}
	return HistoryPage{Items: out, Total: total, Page: page, PageSize: pageSize}, nil
}

// CountHistory 返回部署历史总条数。
func (s *Store) CountHistory() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM deploy_history`).Scan(&n)
	return n, err
}

// toLocalTime 把库里存的时间转成本地时区显示。
//
// deploy_history.deployed_at 用的是 SQLite 的 CURRENT_TIMESTAMP，
// 它返回的是 **UTC**（且不带时区标记）。直接显示会比真实时间早一个时差 ——
// 东八区就是早 8 小时，看起来像"部署时间是凌晨三点"。
//
// 统一策略：**库里存 UTC，读出来转本地**。这样历史数据与新写入的数据
// 语义一致，不需要再区分新老格式。
func toLocalTime(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	layouts := []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04:05.999999999",
		time.RFC3339,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			// time.Parse 对没有时区信息的格式按 UTC 解析 —— 正是我们要的。
			return t.Local().Format("2006-01-02 15:04:05")
		}
	}
	return s
}

// AddHistory 写入一条部署历史。
//
// durationMs 是从点击「部署」到结束的总耗时；startupMs 是启动脚本执行完
// 到探活确认应用起来的耗时（没有探活时为 0）。
func (s *Store) AddHistory(appID int, appName, jarName, serverIP, status string, durationMs, startupMs int64) {
	_, _ = s.db.Exec(`INSERT INTO deploy_history (app_id, app_name, jar_name, server_ip, status, duration_ms, startup_ms)
		VALUES (?,?,?,?,?,?,?)`, appID, appName, jarName, serverIP, status, durationMs, startupMs)
}

// ─── 主机密钥 ────────────────────────────────────────────────────────────────

// GetHostKey 查询已信任的主机密钥指纹。
func (s *Store) GetHostKey(host string, port int) (string, bool) {
	var fp string
	err := s.db.QueryRow(`SELECT fingerprint FROM host_keys WHERE host=? AND port=?`, host, port).Scan(&fp)
	if err != nil {
		return "", false
	}
	return fp, true
}

// SaveHostKey 保存主机密钥指纹。
func (s *Store) SaveHostKey(host string, port int, fingerprint, keyType string) {
	_, _ = s.db.Exec(`INSERT OR REPLACE INTO host_keys (host, port, fingerprint, key_type, added_at)
		VALUES (?,?,?,?,datetime('now','localtime'))`, host, port, fingerprint, keyType)
}

// DeleteHostKey 删除主机密钥记录（用于重新信任）。
func (s *Store) DeleteHostKey(host string, port int) error {
	_, err := s.db.Exec(`DELETE FROM host_keys WHERE host=? AND port=?`, host, port)
	return err
}

// ListHostKeys 返回全部主机密钥记录。
func (s *Store) ListHostKeys() ([]HostKey, error) {
	rows, err := s.db.Query(`SELECT host, port, fingerprint, COALESCE(key_type,''), COALESCE(added_at,'')
		FROM host_keys ORDER BY host, port`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HostKey{}
	for rows.Next() {
		var v HostKey
		if err := rows.Scan(&v.Host, &v.Port, &v.Fingerprint, &v.KeyType, &v.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ─── 服务器分组 ────────────────────────────────────────────────────────────────

// ListGroups 返回全部分组，按创建顺序排列。
//
// 分组有两个来源：server_groups 表（用户主动建的，可能是空的）与
// servers.group_name（历史数据里已有的分组名）。这里取并集，
// 旧库里的分组不会因为「没建过」而消失。
func (s *Store) ListGroups() ([]Group, error) {
	counts := map[string]int{}
	rows, err := s.db.Query(`SELECT COALESCE(group_name,''), COUNT(*) FROM servers GROUP BY group_name`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if name != "" {
			counts[name] = n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	order := map[string]int{}
	grows, err := s.db.Query(`SELECT name, sort_order FROM server_groups ORDER BY sort_order, id`)
	if err != nil {
		return nil, err
	}
	for grows.Next() {
		var name string
		var so int
		if err := grows.Scan(&name, &so); err != nil {
			grows.Close()
			return nil, err
		}
		order[name] = so
	}
	grows.Close()
	if err := grows.Err(); err != nil {
		return nil, err
	}

	names := map[string]bool{}
	for n := range counts {
		names[n] = true
	}
	for n := range order {
		names[n] = true
	}

	out := make([]Group, 0, len(names))
	for name := range names {
		so, ok := order[name]
		if !ok {
			// 历史分组（只有 servers.group_name，没有建过）：排在用户分组之后
			so = 100000
		}
		out = append(out, Group{Name: name, SortOrder: so, ServerCount: counts[name]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// CreateGroup 新建一个分组。已存在同名分组时直接返回它的 ID。
func (s *Store) CreateGroup(name string) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, errors.New("分组名称不能为空")
	}
	var id int
	err := s.db.QueryRow(`SELECT id FROM server_groups WHERE name=?`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	var maxOrder sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(sort_order) FROM server_groups`).Scan(&maxOrder); err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`INSERT INTO server_groups (name, sort_order) VALUES (?,?)`, name, int(maxOrder.Int64)+1)
	if err != nil {
		return 0, err
	}
	newID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return int(newID), nil
}

// RenameGroup 重命名分组。目标名已存在时把源分组的服务器并过去。
func (s *Store) RenameGroup(oldName, newName string) error {
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return errors.New("分组名称不能为空")
	}
	if oldName == newName {
		return nil
	}

	var exists int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM server_groups WHERE name=?`, newName).Scan(&exists)
	if err != nil {
		return err
	}
	if exists > 0 {
		// 同名分组已存在：合并，源分组直接消失
		if _, err := s.db.Exec(`UPDATE servers SET group_name=? WHERE group_name=?`, newName, oldName); err != nil {
			return err
		}
		_, err = s.db.Exec(`DELETE FROM server_groups WHERE name=?`, oldName)
		return err
	}

	if _, err := s.db.Exec(`UPDATE server_groups SET name=? WHERE name=?`, newName, oldName); err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE servers SET group_name=? WHERE group_name=?`, newName, oldName)
	return err
}

// DeleteGroup 删除分组，其下的服务器回到「未归类」（根层）。
func (s *Store) DeleteGroup(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("分组名称不能为空")
	}
	if _, err := s.db.Exec(`UPDATE servers SET group_name='' WHERE group_name=?`, name); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM server_groups WHERE name=?`, name)
	return err
}

// MoveServersToGroup 把若干台服务器移动到指定分组。group 为空表示移出分组。
func (s *Store) MoveServersToGroup(serverIDs []int, group string) error {
	group = strings.TrimSpace(group)
	if len(serverIDs) == 0 {
		return nil
	}
	if group != "" {
		if _, err := s.CreateGroup(group); err != nil {
			return err
		}
	}
	placeholders := make([]string, 0, len(serverIDs))
	args := make([]any, 0, len(serverIDs)+1)
	for _, id := range serverIDs {
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	args = append(args, group)
	_, err := s.db.Exec(
		`UPDATE servers SET group_name=? WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	return err
}

// ensureGroup 在给服务器指定分组名时，保证分组存在于分组表里。
// 这样分组列表里能看到它，也能被重命名 / 删除。
func (s *Store) ensureGroup(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	_, _ = s.CreateGroup(name)
}
