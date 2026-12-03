// Package secrets 负责服务器密码的加解密。
//
// 新版使用 Windows DPAPI（用户级）加密：密钥由系统保管，与登录账户绑定，
// 不再像旧版那样把种子写死在代码里。
//
// 旧版用 cryptography.Fernet 加密（固定密钥 sha256("jingzhu-deploy-tool-secret-key-2024")），
// 这里保留了解密实现，用于把历史数据平滑迁移到 DPAPI。
package secrets

import (
	"errors"
	"fmt"
	"strings"
)

// DPAPIPrefix 是 DPAPI 密文的标记前缀，用于与旧版 Fernet 密文区分。
const DPAPIPrefix = "dpapi:"

// ErrNotDPAPI 表示该值不是 DPAPI 密文。
var ErrNotDPAPI = errors.New("不是 DPAPI 密文")

// Protect 使用 DPAPI 加密明文，返回带前缀的密文。
func Protect(plain string) (string, error) {
	return protect(plain)
}

// Unprotect 解密带 dpapi: 前缀的密文。
func Unprotect(blob string) (string, error) {
	if !strings.HasPrefix(blob, DPAPIPrefix) {
		return "", ErrNotDPAPI
	}
	return unprotect(strings.TrimPrefix(blob, DPAPIPrefix))
}

// DecryptAny 依次尝试 DPAPI 与旧版 Fernet。
// 返回明文以及是否发生了格式升级（true 表示需要回写数据库）。
func DecryptAny(stored string) (plain string, upgraded bool, err error) {
	if strings.HasPrefix(stored, DPAPIPrefix) {
		p, e := unprotect(strings.TrimPrefix(stored, DPAPIPrefix))
		if e != nil {
			return "", false, e
		}
		return p, false, nil
	}

	// 旧版 Fernet
	p, e := DecryptLegacy(stored)
	if e != nil {
		return "", false, e
	}
	return p, true, nil
}

// DecryptLegacy 解密旧版 Fernet token。
//
// Fernet 格式（https://github.com/fernet/spec）：
//
//	version(1) || timestamp(8) || IV(16) || ciphertext || HMAC-SHA256(32)
//
// 32 字节密钥切成两半：前 16 字节是签名密钥，后 16 字节是 AES-128-CBC 加密密钥。
// 该格式已用本机真实数据库中的三条密文校验过 HMAC。
func DecryptLegacy(token string) (string, error) {
	raw, err := decodeB64URL(token)
	if err != nil {
		return "", fmt.Errorf("旧密文 base64 解码失败: %w", err)
	}
	// 最短长度 = 1 + 8 + 16 + 16(一组密文块) + 32
	if len(raw) < 73 {
		return "", errors.New("旧密文长度异常")
	}
	if raw[0] != 0x80 {
		return "", errors.New("旧密文版本号异常")
	}

	body := raw[:len(raw)-32]
	mac := raw[len(raw)-32:]

	key := legacyKey()
	macSum := hmacSHA256(key[:16], body)
	if !hmacEqual(macSum, mac) {
		return "", errors.New("旧密文签名校验失败")
	}

	iv := raw[9:25]
	ct := raw[25 : len(raw)-32]
	if len(ct) == 0 || len(ct)%aesBlockSize != 0 {
		return "", errors.New("旧密文密文块长度异常")
	}

	block, err := aesNewCipher(key[16:])
	if err != nil {
		return "", err
	}
	pt := make([]byte, len(ct))
	cbcDecrypt(block, iv, pt, ct)

	pad := int(pt[len(pt)-1])
	if pad <= 0 || pad > aesBlockSize || pad > len(pt) {
		return "", errors.New("旧密文填充异常")
	}
	for _, b := range pt[len(pt)-pad:] {
		if int(b) != pad {
			return "", errors.New("旧密文填充异常")
		}
	}
	return string(pt[:len(pt)-pad]), nil
}
