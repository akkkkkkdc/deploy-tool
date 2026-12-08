package store

import (
	"testing"
)

// TestSaveAppBranch 分支要能存进去、取出来、改掉 ——
// 界面上选的分支存在这里，部署时才用得上。
func TestSaveAppBranch(t *testing.T) {
	st, _ := newTestStore(t)

	// 新建：带分支存进去
	id, err := st.SaveApp(App{
		ServerID:         1,
		Name:             "带分支的应用",
		JarName:          "app.jar",
		ShName:           "start.sh",
		LocalProjectPath: `D:\work\demo`,
		Branch:           "feature/login",
	})
	if err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	got, err := st.GetApp(id)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if got.Branch != "feature/login" {
		t.Fatalf("分支应当是 feature/login，实际 %q", got.Branch)
	}

	// 列表里也得带上（界面靠 ListApps 拿全量）
	apps, err := st.ListApps()
	if err != nil {
		t.Fatalf("列应用失败: %v", err)
	}
	found := false
	for _, a := range apps {
		if a.ID == id {
			found = true
			if a.Branch != "feature/login" {
				t.Fatalf("列表里的分支应当是 feature/login，实际 %q", a.Branch)
			}
		}
	}
	if !found {
		t.Fatal("列表里没有刚存的应用")
	}

	// 改分支
	got.Branch = "release/1.0"
	if _, err := st.SaveApp(got); err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	again, err := st.GetApp(id)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if again.Branch != "release/1.0" {
		t.Fatalf("改完分支应当是 release/1.0，实际 %q", again.Branch)
	}

	// 清空分支（用户把下拉框改回「不指定」）
	again.Branch = ""
	if _, err := st.SaveApp(again); err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	clear, err := st.GetApp(id)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if clear.Branch != "" {
		t.Fatalf("分支应当被清空，实际 %q", clear.Branch)
	}
}

// TestAppBranchDefaultsToEmpty 老库里没有 branch 这一列，读出来要是空串而不是报错。
func TestAppBranchDefaultsToEmpty(t *testing.T) {
	st, aid := newTestStore(t)
	got, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if got.Branch != "" {
		t.Fatalf("老应用没配分支，应当是空串，实际 %q", got.Branch)
	}
}

// TestConfigRoundTripKeepsBranch 分支要能跟着配置导出再导入回来 ——
// 换台机器接着用同一个应用配置，分支不能丢。
func TestConfigRoundTripKeepsBranch(t *testing.T) {
	src := openTestStore(t)
	if _, err := src.SaveServer(Server{
		Name: "生产机", IP: "192.168.90.16", Port: 22, Username: "root",
	}, ServerAuth{Password: "pw"}); err != nil {
		t.Fatalf("存服务器失败: %v", err)
	}
	if _, err := src.SaveApp(App{
		ServerID: 1, Name: "行业应用", JarName: "industry.jar", ShName: "start.sh",
		ServerPath: "/opt/app", LocalProjectPath: `D:\work\demo`,
		Branch: "feature/login", ProbeEnabled: true,
	}); err != nil {
		t.Fatalf("存应用失败: %v", err)
	}

	cfg, err := src.ExportConfig()
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	if len(cfg.Apps) != 1 || cfg.Apps[0].Branch != "feature/login" {
		t.Fatalf("导出文件里应当带着分支，实际 %+v", cfg.Apps)
	}

	dst := openTestStore(t)
	if _, err := dst.ImportConfig(cfg); err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	apps, err := dst.ListApps()
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 {
		t.Fatalf("导入后应当有 1 个应用，实际 %d", len(apps))
	}
	if apps[0].Branch != "feature/login" {
		t.Fatalf("导入后分支应当还在，实际 %q", apps[0].Branch)
	}
}

// TestSetAppBranch 单独改部署分支：只翻 branch，其它字段一个字都不能动。
//
// 这是详情页那个分支徽标背后真正的写库动作 ——
// 走单独接口而不是让前端拿整个应用对象回存，
// 是为了不把这个应用其它配置一起覆盖掉
// （别处刚改过的探活开关、端口号什么的就这么丢了）。
func TestSetAppBranch(t *testing.T) {
	st, aid := newTestStore(t)

	before, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取应用失败: %v", err)
	}
	if before.Branch != "" {
		t.Fatalf("新建应用的分支应当是空串，实际 %q", before.Branch)
	}

	if err := st.SetAppBranch(aid, "feature"); err != nil {
		t.Fatalf("改分支失败: %v", err)
	}
	after, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取应用失败: %v", err)
	}
	if after.Branch != "feature" {
		t.Fatalf("分支应当是 feature，实际 %q", after.Branch)
	}

	// 其它配置必须原封不动。
	if after.Name != before.Name ||
		after.JarName != before.JarName ||
		after.ShName != before.ShName ||
		after.ShPath != before.ShPath ||
		after.MavenModule != before.MavenModule ||
		after.LocalProjectPath != before.LocalProjectPath ||
		after.ScriptArgs != before.ScriptArgs ||
		after.ServerPath != before.ServerPath ||
		after.ProbeURL != before.ProbeURL ||
		after.ProbeLog != before.ProbeLog ||
		after.ServerID != before.ServerID ||
		after.ProbeEnabled != before.ProbeEnabled {
		t.Fatalf("改分支时改动了其它字段:\nbefore=%+v\nafter =%+v", before, after)
	}

	// 空串 = 跟随本地当前分支 —— 合法，得能改回去。
	if err := st.SetAppBranch(aid, ""); err != nil {
		t.Fatalf("清空分支失败: %v", err)
	}
	again, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取应用失败: %v", err)
	}
	if again.Branch != "" {
		t.Fatalf("分支应当被清空，实际 %q", again.Branch)
	}

	// 首尾空白不能进库 —— 否则界面上会显示成 " feature "。
	if err := st.SetAppBranch(aid, "  feature  "); err != nil {
		t.Fatalf("改分支失败: %v", err)
	}
	trimmed, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取应用失败: %v", err)
	}
	if trimmed.Branch != "feature" {
		t.Fatalf("分支名应当去掉首尾空白，实际 %q", trimmed.Branch)
	}
}

// TestSetAppBranchUnknownApp 不存在的应用要报错，不能静默成功。
func TestSetAppBranchUnknownApp(t *testing.T) {
	st, _ := newTestStore(t)
	if err := st.SetAppBranch(999999, "feature"); err == nil {
		t.Fatal("给不存在的应用改分支应当报错")
	}
}
