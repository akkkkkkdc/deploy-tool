package deploy

import "testing"

// TestRollbackPolicyShould 把「什么时候自动回滚、什么时候不」钉死。
//
// 这几条是硬约束 —— 踩错任何一条都是在用户的生产环境上乱动。
func TestRollbackPolicyShould(t *testing.T) {
	cases := []struct {
		name string
		p    RollbackPolicy
		want bool
	}{
		{
			name: "开关关着 → 不回滚",
			p:    RollbackPolicy{Enabled: false, Mode: ModeFull, BackupVersion: "app.jar.1700000000"},
			want: false,
		},
		{
			name: "开关开着 + 有备份 + 完整部署 → 回滚",
			p:    RollbackPolicy{Enabled: true, Mode: ModeFull, BackupVersion: "app.jar.1700000000"},
			want: true,
		},
		{
			name: "开关开着 + 有备份 + 只上传 → 回滚",
			p:    RollbackPolicy{Enabled: true, Mode: ModeUpload, BackupVersion: "app.jar.1700000000"},
			want: true,
		},
		{
			name: "用户取消了 → 不回滚（取消 = 别碰这台机器）",
			p:    RollbackPolicy{Enabled: true, Mode: ModeFull, BackupVersion: "app.jar.1700000000", Canceled: true},
			want: false,
		},
		{
			name: "没有备份 → 不回滚（没还原点）",
			p:    RollbackPolicy{Enabled: true, Mode: ModeFull, BackupVersion: ""},
			want: false,
		},
		{
			name: "只重启 → 不回滚（没换 jar，回滚等于倒退）",
			p:    RollbackPolicy{Enabled: true, Mode: ModeRestart, BackupVersion: "app.jar.1700000000"},
			want: false,
		},
		{
			name: "回滚模式 → 不回滚（回滚的回滚只会更乱）",
			p:    RollbackPolicy{Enabled: true, Mode: ModeRollback, BackupVersion: "app.jar.1700000000"},
			want: false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.p.Should(); got != c.want {
				t.Errorf("Should() = %v，期望 %v（理由：%s）", got, c.want, c.p.Reason())
			}
		})
	}
}

// TestRollbackPolicyReason 回滚不了的时候必须**说得出理由** ——
// 这个理由会原样打给用户看，不能是空串。
func TestRollbackPolicyReason(t *testing.T) {
	cases := []struct {
		name string
		p    RollbackPolicy
	}{
		{"开关关着", RollbackPolicy{Enabled: false, Mode: ModeFull, BackupVersion: "v"}},
		{"用户取消", RollbackPolicy{Enabled: true, Mode: ModeFull, BackupVersion: "v", Canceled: true}},
		{"没有备份", RollbackPolicy{Enabled: true, Mode: ModeFull}},
		{"只重启", RollbackPolicy{Enabled: true, Mode: ModeRestart, BackupVersion: "v"}},
		{"回滚模式", RollbackPolicy{Enabled: true, Mode: ModeRollback, BackupVersion: "v"}},
		{"未知模式", RollbackPolicy{Enabled: true, Mode: Mode("wat"), BackupVersion: "v"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := c.p.Reason()
			if r == "" {
				t.Fatalf("不能回滚的时候必须给出理由")
			}
			if c.p.Should() {
				t.Errorf("不该回滚，但 Should() 返回了 true")
			}
		})
	}

	// 能回滚的时候理由必须是空串。
	ok := RollbackPolicy{Enabled: true, Mode: ModeFull, BackupVersion: "app.jar.1700000000"}
	if ok.Reason() != "" {
		t.Errorf("能回滚时理由应为空串，实际 %q", ok.Reason())
	}
	if !ok.Should() {
		t.Errorf("Should() 应当是 true")
	}
}
