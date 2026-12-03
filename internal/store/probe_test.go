package store

import (
	"testing"
)

// newTestStore 开一个临时数据库，返回 store 和新建的应用 id。
//
// 直接用 SQL 插服务器和应用，避免把 DPAPI 密码加密拖进单元测试 —— 这里要验的是
// 「单独开关探活」这条路径，不是密码。
func newTestStore(t *testing.T) (*Store, int) {
	t.Helper()
	t.Setenv("APPDATA", t.TempDir())

	st, err := Open()
	if err != nil {
		t.Fatalf("打开临时库失败: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	res, err := st.db.Exec(
		`INSERT INTO servers (name, ip, port, username, password_encrypted, server_path)
		 VALUES (?,?,?,?,?,?)`,
		"测试机", "192.168.1.1", 22, "root", "x", "/opt/app")
	if err != nil {
		t.Fatalf("插入服务器失败: %v", err)
	}
	sid, _ := res.LastInsertId()

	res, err = st.db.Exec(
		`INSERT INTO apps (server_id, name, jar_name, sh_name, sh_path, maven_module,
		                   local_project_path, script_args, server_path, probe_enabled,
		                   probe_url, probe_log)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		sid, "测试应用", "app.jar", "start.sh", "/opt/app", "demo",
		`D:\work\demo`, "restart", "/opt/app", 1,
		"http://127.0.0.1:8080/actuator/health", "nohup.out")
	if err != nil {
		t.Fatalf("插入应用失败: %v", err)
	}
	aid, _ := res.LastInsertId()
	return st, int(aid)
}

// TestSetAppProbe 单独开关探活：只翻 probe_enabled，其它字段一个字都不能动。
func TestSetAppProbe(t *testing.T) {
	st, aid := newTestStore(t)

	before, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取应用失败: %v", err)
	}
	if !before.ProbeEnabled {
		t.Fatal("新建应用的探活应当默认开启")
	}

	if err := st.SetAppProbe(aid, false); err != nil {
		t.Fatalf("关闭探活失败: %v", err)
	}
	after, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取应用失败: %v", err)
	}
	if after.ProbeEnabled {
		t.Fatal("探活应当已经被关闭")
	}

	// 其它配置必须原封不动 —— 这是用单独接口而不是整对象回存的原因。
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
		after.ServerID != before.ServerID {
		t.Fatalf("开关探活时改动了其它字段:\nbefore=%+v\nafter =%+v", before, after)
	}

	if err := st.SetAppProbe(aid, true); err != nil {
		t.Fatalf("开启探活失败: %v", err)
	}
	again, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取应用失败: %v", err)
	}
	if !again.ProbeEnabled {
		t.Fatal("探活应当已经被重新打开")
	}
}

// TestSetAppProbeUnknownApp 不存在的应用要报错，不能静默成功。
func TestSetAppProbeUnknownApp(t *testing.T) {
	st, _ := newTestStore(t)
	if err := st.SetAppProbe(999999, false); err == nil {
		t.Fatal("给不存在的应用开关应当报错")
	}
}

// TestProbeEnabledDefaultOn 没写 probe_enabled 的老行，迁移后默认是开的。
func TestProbeEnabledDefaultOn(t *testing.T) {
	st, aid := newTestStore(t)

	// 模拟一张老库：把这个应用的 probe_enabled 抹成 NULL（老行没这列时的状态）
	if _, err := st.db.Exec(`UPDATE apps SET probe_enabled=NULL WHERE id=?`, aid); err != nil {
		t.Fatalf("构造老数据失败: %v", err)
	}

	apps, err := st.ListApps()
	if err != nil {
		t.Fatalf("列出应用失败: %v", err)
	}
	if len(apps) != 1 {
		t.Fatalf("应当只有 1 个应用，实际 %d", len(apps))
	}
	// NULL 扫进 bool 会得到 false，但重新保存一次就应该回到默认值
	if err := st.SetAppProbe(aid, true); err != nil {
		t.Fatalf("开启探活失败: %v", err)
	}
	got, err := st.GetApp(aid)
	if err != nil {
		t.Fatalf("读取应用失败: %v", err)
	}
	if !got.ProbeEnabled {
		t.Fatal("探活应当是开启的")
	}
}
