package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

const aesBlockSize = 16

// legacySeed 是旧版 (Python cryptography.Fernet) 使用的固定种子。
// 仅用于解密历史数据；新版写入的密文一律走 DPAPI。
var legacySeed = []byte("jingzhu-deploy-tool-secret-key-2024")

func legacyKey() []byte {
	sum := sha256.Sum256(legacySeed)
	return sum[:]
}

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}

func hmacEqual(a, b []byte) bool { return hmac.Equal(a, b) }

func aesNewCipher(key []byte) (cipher.Block, error) {
	if len(key) != 16 {
		return nil, errors.New("AES-128 密钥长度必须为 16 字节")
	}
	return aes.NewCipher(key)
}

func cbcDecrypt(block cipher.Block, iv, dst, src []byte) {
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(dst, src)
}

// decodeB64URL 同时兼容带填充与不带填充的 base64url。
func decodeB64URL(s string) ([]byte, error) {
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(s)
}
