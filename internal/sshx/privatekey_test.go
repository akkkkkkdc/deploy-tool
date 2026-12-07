package sshx

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// makeOpenSSHPem 生成一把 OpenSSH 格式的私钥（PEM 文本）。
func makeOpenSSHPem(t *testing.T, passphrase string) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "deploy-tool-test")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "deploy-tool-test", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

// TestParsePrivateKeyOK 正常私钥要能解析出来。
func TestParsePrivateKeyOK(t *testing.T) {
	pemText := makeOpenSSHPem(t, "")
	signer, err := ParsePrivateKey(pemText, "")
	if err != nil {
		t.Fatalf("解析私钥失败: %v", err)
	}
	if signer == nil {
		t.Fatal("签名器不该是 nil")
	}
}

// TestParsePrivateKeyToleratesClipboard 从记事本里复制的东西要能直接用。
//
// 用户多半是从记事本 / 记事贴里复制的私钥，带着 CRLF 和 BOM。
func TestParsePrivateKeyToleratesClipboard(t *testing.T) {
	pemText := makeOpenSSHPem(t, "")
	dirty := "\ufeff" + strings.ReplaceAll(pemText, "\n", "\r\n") + "\r\n\r\n  "

	if _, err := ParsePrivateKey(dirty, ""); err != nil {
		t.Fatalf("带 CRLF / BOM 的私钥应当能解析: %v", err)
	}
}

// TestParsePrivateKeyWithPassphrase 带口令的私钥。
func TestParsePrivateKeyWithPassphrase(t *testing.T) {
	pemText := makeOpenSSHPem(t, "s3cret")

	if _, err := ParsePrivateKey(pemText, "s3cret"); err != nil {
		t.Fatalf("口令正确时应当能解析: %v", err)
	}

	// 没填口令 —— 必须明确告诉用户「这把私钥要口令」，而不是丢一句看不懂的。
	_, err := ParsePrivateKey(pemText, "")
	if err == nil {
		t.Fatal("缺口令时应当报错")
	}
	if !strings.Contains(err.Error(), "口令") {
		t.Errorf("报错应当提到口令，实际：%v", err)
	}

	// 口令错了。
	_, err = ParsePrivateKey(pemText, "wrong")
	if err == nil {
		t.Fatal("口令错误时应当报错")
	}
}

// TestParsePrivateKeyPKCS1 PKCS#1 的 RSA 私钥也要认。
func TestParsePrivateKeyPKCS1(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	pemText := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der}))

	if _, err := ParsePrivateKey(pemText, ""); err != nil {
		t.Fatalf("PKCS#1 私钥应当能解析: %v", err)
	}
}

// TestParsePrivateKeyRejectsGarbage 乱七八糟的内容要报错，不能当成有效私钥。
func TestParsePrivateKeyRejectsGarbage(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"not a key at all",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nZm9vYmFy\n-----END OPENSSH PRIVATE KEY-----",
	}
	for _, c := range cases {
		if _, err := ParsePrivateKey(c, ""); err == nil {
			t.Errorf("这段内容不该被当成有效私钥：%q", c)
		}
	}
}

// TestValidatePrivateKey 校验函数与解析函数结论一致。
func TestValidatePrivateKey(t *testing.T) {
	pemText := makeOpenSSHPem(t, "")
	if err := ValidatePrivateKey(pemText, ""); err != nil {
		t.Fatalf("不该报错: %v", err)
	}
	if err := ValidatePrivateKey("垃圾", ""); err == nil {
		t.Fatal("垃圾内容应当报错")
	}
}

// TestAuthMethods 认证方式的组装。
func TestAuthMethods(t *testing.T) {
	// 什么都没有 → 报错。
	if _, err := authMethods(Auth{}); err == nil {
		t.Error("没有凭据时应当报错")
	}
	// 只有密码 → 一种方式。
	m, err := authMethods(Auth{Password: "pw"})
	if err != nil {
		t.Fatalf("不该报错: %v", err)
	}
	if len(m) != 2 { // 密码 + keyboard-interactive
		t.Errorf("密码认证应有 2 种方式，实际 %d", len(m))
	}
	// 私钥 + 密码 → 两种都有。
	m, err = authMethods(Auth{Password: "pw", PrivateKey: makeOpenSSHPem(t, "")})
	if err != nil {
		t.Fatalf("不该报错: %v", err)
	}
	if len(m) != 3 { // 公钥 + 密码 + keyboard-interactive
		t.Errorf("私钥 + 密码应有 3 种方式，实际 %d", len(m))
	}
	// 私钥坏了 → 立刻报错。
	if _, err := authMethods(Auth{PrivateKey: "垃圾"}); err == nil {
		t.Error("坏私钥应当报错")
	}
}
