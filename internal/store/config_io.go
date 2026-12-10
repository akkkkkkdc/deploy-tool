package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 配置导入 / 导出。
//
// 导出的用途是「把服务器和应用的**定义**搬到另一台机器上」。
//
// **导出文件里不含任何凭据。** 密码和私钥在库里是 DPAPI 密文，
// 密文与当前 Windows 账户绑定 —— 搬到别的机器上根本解不开。
// 把解不开的密文导出去更糟：对方会以为"密码已经带过来了"，
// 结果每次部署都认证失败，还查不出原因。
// 所以导出只带一个「原来有没有设过凭据」的标记，导入后由用户自己补。

// ConfigVersion 导出格式版本。
//
// 以后格式变了就往上加；导入时版本比这个新的一律拒绝，
// 别拿老程序去读新格式的数据（读不懂的部分会被静默丢掉）。
const ConfigVersion = 1

// ConfigServer 导出的服务器定义。
type ConfigServer struct {
	Name       string `json:"name"`
	IP         string `json:"ip"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	ServerPath string `json:"serverPath"`
	Remark     string `json:"remark"`
	Group      string `json:"group"`
	// AuthType 原配置用的认证方式（password / key）。
	AuthType string `json:"authType"`
	// HasPassword 原机器上是否设过密码（只是标记，不含密码本身）。
	HasPassword bool `json:"hasPassword"`
	// HasPrivateKey 原机器上是否存过私钥（只是标记，不含私钥本身）。
	HasPrivateKey bool `json:"hasPrivateKey"`
}

// ConfigApp 导出的应用定义。
type ConfigApp struct {
	// ServerIP / ServerPort 指向所属服务器。
	// 应用表里存的是 server_id（本地自增主键），跨机器没有意义。
	ServerIP   string `json:"serverIp"`
	ServerPort int    `json:"serverPort"`
	Name       string `json:"name"`
	JarName    string `json:"jarName"`
	ShName     string `json:"shName"`
	ShPath     string `json:"shPath"`
	// ScriptArgs 启动脚本参数（restart / 其它参数串）。
	ScriptArgs       string `json:"scriptArgs"`
	MavenModule      string `json:"mavenModule"`
	LocalProjectPath string `json:"localProjectPath"`
	// Branch 打包时用的分支（留空 = 就地用当前目录）。
	Branch string `json:"branch"`
	// ServerPath 这个应用在远端的部署目录。
	ServerPath string `json:"serverPath"`
	// ProbeEnabled 部署后是否做启动探活。
	ProbeEnabled bool `json:"probeEnabled"`
	// ProbeURL 健康检查地址（可选）。
	ProbeURL string `json:"probeUrl"`
	// ProbeLog 启动日志文件名（可选，相对远端部署目录）。
	ProbeLog string `json:"probeLog"`
	// ProbePort 服务端口（可选）。
	ProbePort int `json:"probePort"`
	// ProbeTimeoutSec 探活时间预算（秒）。
	ProbeTimeoutSec int `json:"probeTimeoutSec"`
}

// ConfigSettings 导出的全局设置。
//
// **不含 mavenRealm** —— 那是 maven 私服的账号密码，属于凭据。
type ConfigSettings struct {
	JDKHome   string `json:"jdkHome"`
	MavenHome string `json:"mavenHome"`
	MavenRepo string `json:"mavenRepo"`
	// MavenIncremental 增量构建（跳过 clean）。
	MavenIncremental bool `json:"mavenIncremental"`
	// MavenBatch -B 批处理模式。
	MavenBatch bool `json:"mavenBatch"`
	// MavenSkipTestCompile 跳过测试源码编译。
	MavenSkipTestCompile bool `json:"mavenSkipTestCompile"`
	// MavenOffline 离线构建。
	MavenOffline bool `json:"mavenOffline"`
	// MavenParallel 并行构建。
	MavenParallel bool `json:"mavenParallel"`
}

// Config 一份可移植的配置。
type Config struct {
	// Version 格式版本。
	Version int `json:"version"`
	// ExportedAt 导出时间（RFC3339）。
	ExportedAt string `json:"exportedAt"`
	// Source 导出方（"DeployTool"）。
	Source string `json:"source"`
	// Groups 分组名（按显示顺序）。
	Groups []string `json:"groups"`
	// Servers 服务器定义。
	Servers []ConfigServer `json:"servers"`
	// Apps 应用定义。
	Apps []ConfigApp `json:"apps"`
	// Settings 全局设置。
	Settings ConfigSettings `json:"settings"`
}

// ImportResult 导入结果。
type ImportResult struct {
	// ServersAdded 新建的服务器数。
	ServersAdded int `json:"serversAdded"`
	// ServersUpdated 更新（复用已有）的服务器数。
	ServersUpdated int `json:"serversUpdated"`
	// AppsAdded 新建的应用数。
	AppsAdded int `json:"appsAdded"`
	// AppsUpdated 更新（复用已有）的应用数。
	AppsUpdated int `json:"appsUpdated"`
	// GroupsAdded 新建的分组数。
	GroupsAdded int `json:"groupsAdded"`
	// SettingsImported 是否导入了全局设置。
	SettingsImported bool `json:"settingsImported"`
	// MissingCredentials 导入后仍然没有凭据的服务器名（用户要自己补密码 / 私钥）。
	MissingCredentials []string `json:"missingCredentials"`
	// Warnings 导入过程中的提醒。
	Warnings []string `json:"warnings"`
}

// ExportConfig 导出当前配置。
func (s *Store) ExportConfig() (Config, error) {
	servers, err := s.ListServers()
	if err != nil {
		return Config{}, err
	}
	apps, err := s.ListApps()
	if err != nil {
		return Config{}, err
	}
	groups, err := s.ListGroups()
	if err != nil {
		return Config{}, err
	}
	settings := s.GetSettings()

	cfg := Config{
		Version:    ConfigVersion,
		ExportedAt: time.Now().Format(time.RFC3339),
		Source:     "DeployTool",
		Groups:     []string{},
		Servers:    make([]ConfigServer, 0, len(servers)),
		Apps:       make([]ConfigApp, 0, len(apps)),
	}
	for _, g := range groups {
		if strings.TrimSpace(g.Name) != "" {
			cfg.Groups = append(cfg.Groups, g.Name)
		}
	}
	for _, v := range servers {
		port := v.Port
		if port <= 0 {
			port = 22
		}
		authType := v.AuthType
		if authType == "" {
			authType = AuthTypePassword
		}
		cfg.Servers = append(cfg.Servers, ConfigServer{
			Name:          v.Name,
			IP:            v.IP,
			Port:          port,
			Username:      v.Username,
			ServerPath:    v.ServerPath,
			Remark:        v.Remark,
			Group:         v.Group,
			AuthType:      authType,
			HasPassword:   v.HasPassword,
			HasPrivateKey: v.HasPrivateKey,
		})
	}
	for _, a := range apps {
		port := a.Port
		if port <= 0 {
			port = 22
		}
		cfg.Apps = append(cfg.Apps, ConfigApp{
			ServerIP:         a.IP,
			ServerPort:       port,
			Name:             a.Name,
			JarName:          a.JarName,
			ShName:           a.ShName,
			ShPath:           a.ShPath,
			ScriptArgs:       a.ScriptArgs,
			MavenModule:      a.MavenModule,
			LocalProjectPath: a.LocalProjectPath,
			Branch:           a.Branch,
			ServerPath:       a.ServerPath,
			ProbeEnabled:     a.ProbeEnabled,
			ProbeURL:         a.ProbeURL,
			ProbeLog:         a.ProbeLog,
			ProbePort:        a.ProbePort,
			ProbeTimeoutSec:  a.ProbeTimeoutSec,
		})
	}
	cfg.Settings = ConfigSettings{
		JDKHome:              settings.JDKHome,
		MavenHome:            settings.MavenHome,
		MavenRepo:            settings.MavenRepo,
		MavenIncremental:     settings.MavenIncremental,
		MavenBatch:           settings.MavenBatch,
		MavenSkipTestCompile: settings.MavenSkipTestCompile,
		MavenOffline:         settings.MavenOffline,
		MavenParallel:        settings.MavenParallel,
	}
	return cfg, nil
}

// MarshalConfig 把配置序列化成 JSON（带缩进，方便人看）。
func MarshalConfig(c Config) ([]byte, error) {
	return json.MarshalIndent(c, "", "  ")
}

// ParseConfig 解析导出的 JSON。
func ParseConfig(data []byte) (Config, error) {
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("配置文件格式不对（不是合法的 JSON）: %w", err)
	}
	if c.Version > ConfigVersion {
		return Config{}, fmt.Errorf("这份配置文件来自更新版本的程序（版本 %d，本程序只认到 %d），请升级后再导入",
			c.Version, ConfigVersion)
	}
	if len(c.Servers) == 0 && len(c.Apps) == 0 {
		return Config{}, fmt.Errorf("这份配置文件里既没有服务器也没有应用")
	}
	return c, nil
}

// ImportConfig 把配置导入当前库。
//
// 匹配规则：
//   - 服务器按 **IP + 端口** 认。认得上就更新（名称、用户名、目录、备注、分组），
//     **已有的密码 / 私钥原样保留** —— 导入文件里本来就没有凭据，
//     覆盖掉等于让用户白输一遍。
//   - 认不上就新建。新建的服务器没有凭据，会列进 MissingCredentials，
//     由用户自己补密码或私钥。
//   - 应用按 **所属服务器 + 应用名** 认。认得上就更新，认不上就新建。
//   - 全局设置（JDK / Maven 路径）**只在本地还什么都没配的时候才导入** ——
//     这些路径是本机的事，导进一台已经配好的机器只会把它弄坏。
func (s *Store) ImportConfig(c Config) (ImportResult, error) {
	var res ImportResult
	res.MissingCredentials = []string{}
	res.Warnings = []string{}

	tx, err := s.db.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	// ── 分组 ────────────────────────────────────────────────────────────────
	for _, name := range c.Groups {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM server_groups WHERE name=?`, name).Scan(&exists); err != nil {
			return res, err
		}
		if exists == 0 {
			if _, err := tx.Exec(`INSERT INTO server_groups (name, sort_order) VALUES (?,?)`, name, 0); err != nil {
				return res, err
			}
			res.GroupsAdded++
		}
	}

	// ── 服务器 ──────────────────────────────────────────────────────────────
	// serverIndex 记下「IP+端口 → 服务器 id」，应用导入时要用。
	serverIndex := map[string]int{}
	// usedGroups 收集用到的分组名 —— 分组登记必须等事务提交后再做，
	// 在事务里另开连接写同一个库会跟事务抢锁（SQLite 直接死等）。
	var usedGroups []string
	for _, cs := range c.Servers {
		ip := strings.TrimSpace(cs.IP)
		if ip == "" {
			res.Warnings = append(res.Warnings, fmt.Sprintf("服务器「%s」没有 IP，已跳过", cs.Name))
			continue
		}
		port := cs.Port
		if port <= 0 {
			port = 22
		}
		key := serverKey(ip, port)
		group := strings.TrimSpace(cs.Group)

		var existingID int
		err := tx.QueryRow(`SELECT id FROM servers WHERE ip=? AND port=?`, ip, port).Scan(&existingID)
		if err == nil {
			// 认得上：更新定义，保留凭据。
			if _, err := tx.Exec(`UPDATE servers SET name=?, username=?, server_path=?, remark=?, group_name=? WHERE id=?`,
				cs.Name, cs.Username, cs.ServerPath, cs.Remark, group, existingID); err != nil {
				return res, err
			}
			usedGroups = append(usedGroups, group)
			serverIndex[key] = existingID
			res.ServersUpdated++
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return res, err
		}

		authType := strings.TrimSpace(cs.AuthType)
		if authType != AuthTypeKey {
			authType = AuthTypePassword
		}
		res2, err := tx.Exec(`INSERT INTO servers (name, ip, port, username, password_encrypted,
			server_path, remark, group_name, auth_type)
			VALUES (?,?,?,?,'',?,?,?,?)`,
			cs.Name, ip, port, cs.Username, cs.ServerPath, cs.Remark, group, authType)
		if err != nil {
			return res, err
		}
		newID, err := res2.LastInsertId()
		if err != nil {
			return res, err
		}
		if group != "" {
			usedGroups = append(usedGroups, group)
		}
		serverIndex[key] = int(newID)
		res.ServersAdded++
	}

	// ── 应用 ────────────────────────────────────────────────────────────────
	for _, ca := range c.Apps {
		port := ca.ServerPort
		if port <= 0 {
			port = 22
		}
		serverID, ok := serverIndex[serverKey(strings.TrimSpace(ca.ServerIP), port)]
		if !ok {
			res.Warnings = append(res.Warnings,
				fmt.Sprintf("应用「%s」找不到对应的服务器（%s:%d），已跳过", ca.Name, ca.ServerIP, port))
			continue
		}
		scriptArgs := ca.ScriptArgs
		if strings.TrimSpace(scriptArgs) == "" {
			scriptArgs = "restart"
		}
		probe := 0
		if ca.ProbeEnabled {
			probe = 1
		}

		var existingID int
		err := tx.QueryRow(`SELECT id FROM apps WHERE server_id=? AND name=?`, serverID, ca.Name).Scan(&existingID)
		if err == nil {
			if _, err := tx.Exec(`UPDATE apps SET jar_name=?, sh_name=?, sh_path=?, script_args=?,
				maven_module=?, local_project_path=?, server_path=?, branch=?, probe_enabled=?,
				probe_url=?, probe_log=?, probe_port=?, probe_timeout_sec=? WHERE id=?`,
				ca.JarName, ca.ShName, ca.ShPath, scriptArgs, ca.MavenModule, ca.LocalProjectPath,
				ca.ServerPath, ca.Branch, probe, ca.ProbeURL, ca.ProbeLog, ca.ProbePort,
				ca.ProbeTimeoutSec, existingID); err != nil {
				return res, err
			}
			res.AppsUpdated++
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return res, err
		}

		if _, err := tx.Exec(`INSERT INTO apps (server_id, name, jar_name, sh_name, sh_path, script_args,
			maven_module, local_project_path, server_path, branch, probe_enabled, probe_url, probe_log,
			probe_port, probe_timeout_sec)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			serverID, ca.Name, ca.JarName, ca.ShName, ca.ShPath, scriptArgs, ca.MavenModule,
			ca.LocalProjectPath, ca.ServerPath, ca.Branch, probe, ca.ProbeURL, ca.ProbeLog,
			ca.ProbePort, ca.ProbeTimeoutSec); err != nil {
			return res, err
		}
		res.AppsAdded++
	}

	if err := tx.Commit(); err != nil {
		return res, err
	}

	// 分组登记放在事务外：ensureGroup 自己开连接写库，
	// 事务还没提交时它会一直等锁。
	for _, g := range usedGroups {
		if strings.TrimSpace(g) != "" {
			s.ensureGroup(g)
		}
	}

	// ── 全局设置 ────────────────────────────────────────────────────────────
	local := s.GetSettings()
	if strings.TrimSpace(local.JDKHome) == "" && strings.TrimSpace(local.MavenHome) == "" &&
		strings.TrimSpace(local.MavenRepo) == "" {
		incoming := Settings{
			JDKHome:              c.Settings.JDKHome,
			MavenHome:            c.Settings.MavenHome,
			MavenRepo:            c.Settings.MavenRepo,
			MavenRealm:           local.MavenRealm, // 凭据不跟着走
			MavenIncremental:     c.Settings.MavenIncremental,
			MavenBatch:           c.Settings.MavenBatch,
			MavenSkipTestCompile: c.Settings.MavenSkipTestCompile,
			MavenOffline:         c.Settings.MavenOffline,
			MavenParallel:        c.Settings.MavenParallel,
			// 打包方式是**本机自己的偏好**，不跟着配置文件走 ——
			// 不然导入一次就把「就地打包」悄悄变成「临时副本」了。
			BuildInPlace: local.BuildInPlace,
		}
		if err := s.SaveSettings(incoming); err != nil {
			res.Warnings = append(res.Warnings, "导入全局设置时出错："+err.Error())
		} else {
			res.SettingsImported = true
		}
	} else if strings.TrimSpace(c.Settings.JDKHome) != "" || strings.TrimSpace(c.Settings.MavenHome) != "" {
		res.Warnings = append(res.Warnings,
			"本机已经配过 JDK / Maven 路径，导入文件里的路径没有覆盖 —— 换机器时记得手动核对一下")
	}

	// ── 哪些服务器还缺凭据 ──────────────────────────────────────────────────
	servers, err := s.ListServers()
	if err != nil {
		return res, err
	}
	for _, v := range servers {
		if !v.HasPassword && !v.HasPrivateKey {
			res.MissingCredentials = append(res.MissingCredentials, v.Name)
		}
	}
	return res, nil
}

// serverKey 服务器的跨机器身份：IP + 端口。
func serverKey(ip string, port int) string {
	return strings.ToLower(strings.TrimSpace(ip)) + ":" + fmt.Sprint(port)
}
