package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"testing"
)

// legacyEncrypt 按旧版 (Python cryptography.Fernet) 的规则生成密文：
//
//	version(0x80) || timestamp(8) || IV(16) || AES-128-CBC密文 || HMAC-SHA256(32)
//
// 密钥是 sha256(seed)，前 16 字节做 HMAC 签名、后 16 字节做 AES-128-CBC。
// 这里只在测试里用，用来生成可复现的样本，避免把真实密文写进代码。
func legacyEncrypt(t *testing.T, seed []byte, plain string) string {
	t.Helper()
	key := sha256.Sum256(seed)

	iv := make([]byte, aes.BlockSize)
	for i := range iv {
		iv[i] = byte(i * 7)
	}

	block, err := aes.NewCipher(key[16:])
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	padded := make([]byte, len(plain)+pad)
	copy(padded, plain)
	for i := len(plain); i < len(padded); i++ {
		padded[i] = byte(pad)
	}
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, padded)

	body := make([]byte, 0, 1+8+aes.BlockSize+len(ct))
	body = append(body, 0x80)
	body = append(body, 0, 0, 0, 0, 0, 0, 0, 0) // 时间戳，测试里不校验
	body = append(body, iv...)
	body = append(body, ct...)

	mac := hmac.New(sha256.New, key[:16])
	mac.Write(body)
	body = append(body, mac.Sum(nil)...)

	return base64.URLEncoding.EncodeToString(body)
}

func TestDecryptLegacyRoundTrip(t *testing.T) {
	seed := []byte("jingzhu-deploy-tool-secret-key-2024")
	for _, plain := range []string{"", "a", "hello", "P@ssw0rd!2024", "带中文的密码", "0123456789abcdef"} {
		tok := legacyEncrypt(t, seed, plain)
		got, err := DecryptLegacy(tok)
		if err != nil {
			t.Fatalf("plain=%q: 解密失败: %v", plain, err)
		}
		if got != plain {
			t.Fatalf("plain=%q: 解密结果=%q", plain, got)
		}
	}
}

func TestDecryptLegacyWrongSeed(t *testing.T) {
	tok := legacyEncrypt(t, []byte("jingzhu-deploy-tool-secret-key-2024"), "secret")
	if _, err := DecryptLegacy(tok); err != nil {
		t.Fatalf("正确种子应当能解密: %v", err)
	}
	// 换种子后签名校验必须失败，而不是解出垃圾明文
	old := legacySeed
	legacySeed = []byte("wrong-seed")
	defer func() { legacySeed = old }()
	if _, err := DecryptLegacy(tok); err == nil {
		t.Fatal("错误种子竟然解密成功了")
	}
}

func TestDecryptLegacyRejectsGarbage(t *testing.T) {
	for _, s := range []string{"", "not-base64!!", "AAAA", "gAAAAA"} {
		if _, err := DecryptLegacy(s); err == nil {
			t.Fatalf("垃圾输入 %q 竟然解密成功了", s)
		}
	}
}

func TestDecryptAnyPrefersDPAPI(t *testing.T) {
	// dpapi: 前缀的值不应该被当成 Fernet 处理
	if _, _, err := DecryptAny(DPAPIPrefix + "garbage"); err == nil {
		t.Fatal("损坏的 DPAPI 密文应当报错")
	}
}
