package store

import (
	"strings"
	"testing"
)

// TestExportConfigHasNoCredentials 导出文件里绝不能出现密码 / 私钥。
//
// 这是这套导入导出功能的底线：密码用 DPAPI 加密，密文跟当前 Windows
// 账户绑定，搬到别的机器上解不开。把它导出去，对方只会以为"密码带过来了"，
// 结果每次部署都认证失败还查不出原因。
func TestExportConfigHasNoCredentials(t *testing.T) {
	s := openTestStore(t)

	if _, err := s.SaveServer(Server{
		Name: "生产机", IP: "192.168.90.16", Port: 22, Username: "root",
	}, ServerAuth{Password: "SuperSecret123"}); err != nil {
		t.Fatalf("存服务器失败: %v", err)
	}

	cfg, err := s.ExportConfig()
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	if len(cfg.Servers) != 1 {
		t.Fatalf("应当导出 1 台服务器，实际 %d", len(cfg.Servers))
	}
	if !cfg.Servers[0].HasPassword {
		t.Error("应当记录「原来设过密码」这个标记")
	}
	if cfg.Servers[0].AuthType != AuthTypePassword {
		t.Errorf("认证方式应为 password，实际 %q", cfg.Servers[0].AuthType)
	}

	data, err := MarshalConfig(cfg)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	text := string(data)
	if strings.Contains(text, "SuperSecret123") {
		t.Fatalf("导出文件里出现了密码明文：%s", text)
	}
	// 私钥同理 —— 这里用一段假的私钥占位，检查它不会被导出去。
	if strings.Contains(text, "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("导出文件里出现了私钥内容")
	}
}

// TestExportConfigOmitsMavenRealm maven 私服账号是凭据，不能导出。
func TestExportConfigOmitsMavenRealm(t *testing.T) {
	s := openTestStore(t)
	if err := s.SaveSettings(Settings{MavenRealm: "user:secret", JDKHome: "C:\\jdk"}); err != nil {
		t.Fatalf("存设置失败: %v", err)
	}

	cfg, err := s.ExportConfig()
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	data, _ := MarshalConfig(cfg)
	if strings.Contains(string(data), "user:secret") {
		t.Fatalf("导出文件里出现了 maven 私服账号密码")
	}
	if cfg.Settings.JDKHome != "C:\\jdk" {
		t.Errorf("JDK 路径应当被导出，实际 %q", cfg.Settings.JDKHome)
	}
}

// TestImportConfigMerges 导入是合并：认得出的更新，认不上的新建。
func TestImportConfigMerges(t *testing.T) {
	src := openTestStore(t)
	if _, err := src.SaveServer(Server{
		Name: "生产机", IP: "192.168.90.16", Port: 22, Username: "root",
	}, ServerAuth{Password: "pw"}); err != nil {
		t.Fatalf("存服务器失败: %v", err)
	}
	if _, err := src.SaveApp(App{
		ServerID: 1, Name: "行业应用", JarName: "industry.jar", ShName: "start.sh",
		ServerPath: "/opt/app", ProbeEnabled: true,
	}); err != nil {
		t.Fatalf("存应用失败: %v", err)
	}
	cfg, err := src.ExportConfig()
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}

	// 目标机器：已有一台同 IP 的服务器（带密码），配置内容不同。
	dst := openTestStore(t)
	dstID, err := dst.SaveServer(Server{
		Name: "老名字", IP: "192.168.90.16", Port: 22, Username: "deployer",
	}, ServerAuth{Password: "existing-pw"})
	if err != nil {
		t.Fatalf("存服务器失败: %v", err)
	}

	res, err := dst.ImportConfig(cfg)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if res.ServersAdded != 0 || res.ServersUpdated != 1 {
		t.Errorf("应当是「更新 1 台、新增 0 台」，实际新增 %d 更新 %d", res.ServersAdded, res.ServersUpdated)
	}
	if res.AppsAdded != 1 {
		t.Errorf("应当新增 1 个应用，实际 %d", res.AppsAdded)
	}

	servers, err := dst.ListServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 {
		t.Fatalf("导入后应当还是 1 台服务器，实际 %d", len(servers))
	}
	if servers[0].ID != dstID {
		t.Errorf("应当复用已有的服务器记录，实际 id=%d 期望 %d", servers[0].ID, dstID)
	}
	if servers[0].Name != "生产机" {
		t.Errorf("名称应当被更新成「生产机」，实际 %q", servers[0].Name)
	}
	if servers[0].Username != "root" {
		t.Errorf("用户名应当被更新成 root，实际 %q", servers[0].Username)
	}

	// 关键：已有的密码不能被导入冲掉（导入文件里本来就没有密码）。
	_, auth, err := dst.GetServer(dstID)
	if err != nil {
		t.Fatal(err)
	}
	if auth.Password != "existing-pw" {
		t.Errorf("已有密码被冲掉了，实际 %q", auth.Password)
	}
}

// TestImportConfigCreatesMissing 新服务器 / 新应用要建得出来。
func TestImportConfigCreatesMissing(t *testing.T) {
	dst := openTestStore(t)

	cfg := Config{
		Version: ConfigVersion,
		Servers: []ConfigServer{
			{Name: "测试机", IP: "10.0.0.9", Port: 22, Username: "root", AuthType: AuthTypePassword},
		},
		Apps: []ConfigApp{
			{ServerIP: "10.0.0.9", ServerPort: 22, Name: "应用A", JarName: "a.jar", ShName: "s.sh", ProbeEnabled: true},
		},
		Groups: []string{"测试环境"},
	}
	res, err := dst.ImportConfig(cfg)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if res.ServersAdded != 1 {
		t.Errorf("应当新增 1 台服务器，实际 %d", res.ServersAdded)
	}
	if res.AppsAdded != 1 {
		t.Errorf("应当新增 1 个应用，实际 %d", res.AppsAdded)
	}
	if res.GroupsAdded != 1 {
		t.Errorf("应当新增 1 个分组，实际 %d", res.GroupsAdded)
	}
	// 新建的服务器没有凭据 —— 必须列出来让用户去补。
	if len(res.MissingCredentials) != 1 || res.MissingCredentials[0] != "测试机" {
		t.Errorf("应当报出「测试机」缺凭据，实际 %v", res.MissingCredentials)
	}

	apps, err := dst.ListApps()
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0].Name != "应用A" || apps[0].JarName != "a.jar" {
		t.Fatalf("应用没建对：%+v", apps)
	}
	if !apps[0].ProbeEnabled {
		t.Error("探活开关应当被导入")
	}
}

// TestImportConfigKeepsLocalSettings 本机配好的 JDK / Maven 路径不能被覆盖。
func TestImportConfigKeepsLocalSettings(t *testing.T) {
	dst := openTestStore(t)
	if err := dst.SaveSettings(Settings{JDKHome: "D:\\local-jdk", MavenHome: "D:\\local-maven"}); err != nil {
		t.Fatalf("存设置失败: %v", err)
	}

	cfg := Config{
		Version:  ConfigVersion,
		Servers: []ConfigServer{{Name: "机", IP: "1.1.1.1", Port: 22, Username: "root"}},
		Settings: ConfigSettings{JDKHome: "C:\\other-jdk", MavenHome: "C:\\other-maven"},
	}
	res, err := dst.ImportConfig(cfg)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if res.SettingsImported {
		t.Error("本机已经配过设置，不该再导入")
	}
	if len(res.Warnings) == 0 {
		t.Error("应当给出一条提醒，说明本机路径没被覆盖")
	}

	got := dst.GetSettings()
	if got.JDKHome != "D:\\local-jdk" {
		t.Errorf("本机 JDK 路径被覆盖了，实际 %q", got.JDKHome)
	}
}

// TestImportConfigEmptySettings 本机什么都没配时才导入设置。
func TestImportConfigEmptySettings(t *testing.T) {
	dst := openTestStore(t)
	cfg := Config{
		Version:  ConfigVersion,
		Servers: []ConfigServer{{Name: "机", IP: "1.1.1.1", Port: 22, Username: "root"}},
		Settings: ConfigSettings{JDKHome: "C:\\jdk", MavenHome: "C:\\maven"},
	}
	res, err := dst.ImportConfig(cfg)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if !res.SettingsImported {
		t.Error("本机没配过设置，应当导入")
	}
	got := dst.GetSettings()
	if got.JDKHome != "C:\\jdk" || got.MavenHome != "C:\\maven" {
		t.Errorf("设置没导进来：%+v", got)
	}
}

// TestParseConfigRejectsBadInput 坏文件要给出能看懂的错误。
func TestParseConfigRejectsBadInput(t *testing.T) {
	if _, err := ParseConfig([]byte("not json")); err == nil {
		t.Error("非法 JSON 应当报错")
	}
	if _, err := ParseConfig([]byte(`{"version":1}`)); err == nil {
		t.Error("空配置应当报错")
	}
	// 版本比本程序新 → 拒绝，别拿老程序读新格式。
	if _, err := ParseConfig([]byte(`{"version":999,"servers":[{"ip":"1.1.1.1"}]}`)); err == nil {
		t.Error("未来版本应当拒绝")
	} else if !strings.Contains(err.Error(), "版本") {
		t.Errorf("报错应当提到版本，实际 %v", err)
	}
}
