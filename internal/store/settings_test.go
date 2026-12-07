package store

import (
	"strings"
	"testing"

	"deploytool/internal/secrets"
)

// TestMavenRealmEncryptedAtRest maven 私服账号密码不能明文落库。
func TestMavenRealmEncryptedAtRest(t *testing.T) {
	s := openTestStore(t)

	const plain = "deployer:s3cret-pwd"
	if err := s.SaveSettings(Settings{MavenRealm: plain}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}

	// 直接看库里存的原始值 —— 必须是 DPAPI 密文，且不能出现明文。
	var raw string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key='maven_realm'`).Scan(&raw); err != nil {
		t.Fatalf("读取原始值失败: %v", err)
	}
	if !strings.HasPrefix(raw, secrets.DPAPIPrefix) {
		t.Fatalf("maven_realm 没有加密：%q", raw)
	}
	if strings.Contains(raw, "s3cret-pwd") || strings.Contains(raw, "deployer") {
		t.Fatalf("maven_realm 密文里露出了明文：%q", raw)
	}

	// 读出来必须是明文（前端要显示在输入框里）。
	got := s.GetSettings().MavenRealm
	if got != plain {
		t.Fatalf("读出来的私服凭据不对：%q", got)
	}
}

// TestMavenRealmEmptyStaysEmpty 没填私服凭据时不要写成密文。
func TestMavenRealmEmptyStaysEmpty(t *testing.T) {
	s := openTestStore(t)

	if err := s.SaveSettings(Settings{MavenRealm: ""}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	var raw string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key='maven_realm'`).Scan(&raw); err != nil {
		t.Fatalf("读取原始值失败: %v", err)
	}
	if raw != "" {
		t.Fatalf("空的私服凭据不该落库，实际存了 %q", raw)
	}
	if got := s.GetSettings().MavenRealm; got != "" {
		t.Fatalf("读出来应该是空，实际 %q", got)
	}
}

// TestMavenRealmLegacyPlaintextMigrated 旧库里是明文 —— 打开数据库时要自动升级成密文。
func TestMavenRealmLegacyPlaintextMigrated(t *testing.T) {
	s := openTestStore(t)

	// 模拟老版本写进去的明文。
	const plain = "olduser:oldpwd"
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO settings (key, value) VALUES ('maven_realm', ?)`, plain); err != nil {
		t.Fatalf("写入明文失败: %v", err)
	}
	if err := s.migrateMavenRealm(); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}

	var raw string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key='maven_realm'`).Scan(&raw); err != nil {
		t.Fatalf("读取原始值失败: %v", err)
	}
	if !strings.HasPrefix(raw, secrets.DPAPIPrefix) {
		t.Fatalf("旧明文没有升级成密文：%q", raw)
	}
	if got := s.GetSettings().MavenRealm; got != plain {
		t.Fatalf("迁移后读出来的内容不对：%q", got)
	}
}

// TestMavenRealmMigrationIdempotent 已经是密文了再迁移一次，不该出事。
func TestMavenRealmMigrationIdempotent(t *testing.T) {
	s := openTestStore(t)

	const plain = "u:p"
	if err := s.SaveSettings(Settings{MavenRealm: plain}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	before := ""
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key='maven_realm'`).Scan(&before); err != nil {
		t.Fatalf("读取原始值失败: %v", err)
	}
	if err := s.migrateMavenRealm(); err != nil {
		t.Fatalf("重复迁移失败: %v", err)
	}
	after := ""
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key='maven_realm'`).Scan(&after); err != nil {
		t.Fatalf("读取原始值失败: %v", err)
	}
	if before != after {
		t.Fatalf("重复迁移把密文改了：%q -> %q", before, after)
	}
}
