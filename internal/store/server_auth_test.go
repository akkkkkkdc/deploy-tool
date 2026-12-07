package store

import (
	"testing"
)

// TestSaveServerPrivateKey 私钥要能存下来、读回来，而且不落到明文。
func TestSaveServerPrivateKey(t *testing.T) {
	s := openTestStore(t)

	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----"
	id, err := s.SaveServer(Server{
		Name: "带私钥的机器", IP: "10.1.1.1", Port: 22, Username: "root",
		AuthType: AuthTypeKey,
	}, ServerAuth{PrivateKey: key, Passphrase: "pp"})
	if err != nil {
		t.Fatalf("存服务器失败: %v", err)
	}

	// 列表里只给标记，不给私钥正文。
	servers, err := s.ListServers()
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 {
		t.Fatalf("应当有 1 台服务器，实际 %d", len(servers))
	}
	if !servers[0].HasPrivateKey {
		t.Error("应当标记出「已存私钥」")
	}
	if servers[0].HasPassword {
		t.Error("没存密码就不该说存了密码")
	}
	if servers[0].AuthType != AuthTypeKey {
		t.Errorf("认证方式应为 key，实际 %q", servers[0].AuthType)
	}

	// 明文要能读回来（后端连接时要用）。
	_, auth, err := s.GetServer(id)
	if err != nil {
		t.Fatal(err)
	}
	if auth.PrivateKey != key {
		t.Errorf("私钥读回来不对：%q", auth.PrivateKey)
	}
	if auth.Passphrase != "pp" {
		t.Errorf("口令读回来不对：%q", auth.Passphrase)
	}
}

// TestSaveServerKeepsExistingCredentials 留空表示不修改。
func TestSaveServerKeepsExistingCredentials(t *testing.T) {
	s := openTestStore(t)
	id, err := s.SaveServer(Server{
		Name: "机器", IP: "10.1.1.2", Port: 22, Username: "root", AuthType: AuthTypePassword,
	}, ServerAuth{Password: "pw1"})
	if err != nil {
		t.Fatalf("存服务器失败: %v", err)
	}

	// 只改名字，什么凭据都不给。
	if _, err := s.SaveServer(Server{
		ID: id, Name: "新名字", IP: "10.1.1.2", Port: 22, Username: "root", AuthType: AuthTypePassword,
	}, ServerAuth{}); err != nil {
		t.Fatalf("改服务器失败: %v", err)
	}

	_, auth, err := s.GetServer(id)
	if err != nil {
		t.Fatal(err)
	}
	if auth.Password != "pw1" {
		t.Errorf("密码不该被清掉，实际 %q", auth.Password)
	}
	v, _, err := s.GetServer(id)
	if err != nil {
		t.Fatal(err)
	}
	if v.Name != "新名字" {
		t.Errorf("名字应当被改掉，实际 %q", v.Name)
	}
}

// TestSaveServerSwitchAuthTypeClearsOther 换认证方式要把另一种凭据清掉。
func TestSaveServerSwitchAuthTypeClearsOther(t *testing.T) {
	s := openTestStore(t)
	id, err := s.SaveServer(Server{
		Name: "机器", IP: "10.1.1.3", Port: 22, Username: "root", AuthType: AuthTypePassword,
	}, ServerAuth{Password: "pw1"})
	if err != nil {
		t.Fatalf("存服务器失败: %v", err)
	}

	// 改成私钥认证并给出私钥 → 旧密码要清掉。
	if _, err := s.SaveServer(Server{
		ID: id, Name: "机器", IP: "10.1.1.3", Port: 22, Username: "root", AuthType: AuthTypeKey,
	}, ServerAuth{PrivateKey: "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n-----END OPENSSH PRIVATE KEY-----"}); err != nil {
		t.Fatalf("切私钥失败: %v", err)
	}
	_, auth, err := s.GetServer(id)
	if err != nil {
		t.Fatal(err)
	}
	if auth.Password != "" {
		t.Errorf("切到私钥认证后旧密码应当被清掉，实际 %q", auth.Password)
	}
	if !auth.HasKey() {
		t.Error("私钥应当存下来了")
	}

	// 再切回密码认证 → 私钥要清掉。
	if _, err := s.SaveServer(Server{
		ID: id, Name: "机器", IP: "10.1.1.3", Port: 22, Username: "root", AuthType: AuthTypePassword,
	}, ServerAuth{Password: "pw2"}); err != nil {
		t.Fatalf("切密码失败: %v", err)
	}
	_, auth, err = s.GetServer(id)
	if err != nil {
		t.Fatal(err)
	}
	if auth.PrivateKey != "" {
		t.Errorf("切回密码认证后私钥应当被清掉，实际 %q", auth.PrivateKey)
	}
	if auth.Password != "pw2" {
		t.Errorf("密码应当是 pw2，实际 %q", auth.Password)
	}
}

// TestSaveServerRequiresCredential 新增时至少要有一种凭据。
func TestSaveServerRequiresCredential(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.SaveServer(Server{
		Name: "空机器", IP: "10.1.1.4", Port: 22, Username: "root",
	}, ServerAuth{}); err == nil {
		t.Error("没有凭据时应当报错")
	}
}

// TestSaveServerRejectsUnknownAuthType 未知的认证方式要挡住。
func TestSaveServerRejectsUnknownAuthType(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.SaveServer(Server{
		Name: "机器", IP: "10.1.1.5", Port: 22, Username: "root", AuthType: "magic",
	}, ServerAuth{Password: "pw"}); err == nil {
		t.Error("未知认证方式应当报错")
	}
}
