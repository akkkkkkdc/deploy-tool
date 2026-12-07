package sshx

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// ParsePrivateKey 解析私钥正文，返回可用的签名器。
//
// 支持的格式（x/crypto/ssh 能认的都认）：
//
//	-----BEGIN OPENSSH PRIVATE KEY-----   OpenSSH 新格式（ed25519 / rsa / ecdsa）
//	-----BEGIN RSA PRIVATE KEY-----       PKCS#1
//	-----BEGIN EC PRIVATE KEY-----        SEC1
//	-----BEGIN PRIVATE KEY-----           PKCS#8
//
// 用户多半是从记事本里复制粘贴的，所以要额外容忍：
//   - Windows 记事本的 CRLF 换行
//   - UTF-8 BOM
//   - 首尾空行
//
// passphrase 是私钥口令：私钥带口令时必须给对，否则这里会明确报错，
// 而不是等到连服务器时才报一句看不懂的 "unable to authenticate"。
func ParsePrivateKey(pemText, passphrase string) (ssh.Signer, error) {
	pemText = normalizePEM(pemText)
	if pemText == "" {
		return nil, errors.New("私钥内容为空")
	}

	if strings.TrimSpace(passphrase) != "" {
		signer, err := ssh.ParsePrivateKeyWithPassphrase([]byte(pemText), []byte(passphrase))
		if err != nil {
			return nil, fmt.Errorf("私钥口令不对，或私钥格式无法识别: %w", err)
		}
		return signer, nil
	}

	signer, err := ssh.ParsePrivateKey([]byte(pemText))
	if err == nil {
		return signer, nil
	}
	// 私钥带口令但没填口令 —— 说清楚是哪一种，别让用户猜。
	var needPass *ssh.PassphraseMissingError
	if errors.As(err, &needPass) {
		return nil, errors.New("这把私钥带口令，请在「私钥口令」里填写")
	}
	return nil, fmt.Errorf("私钥格式无法识别（支持 OpenSSH / PKCS#1 / PKCS#8 的 RSA、ECDSA、ED25519）: %w", err)
}

// ValidatePrivateKey 只校验私钥能不能解析，不建立连接。
//
// 保存服务器配置时先跑一遍 —— 私钥贴错了当场就能发现，
// 不用等到部署时连不上服务器才回头找原因。
func ValidatePrivateKey(pemText, passphrase string) error {
	_, err := ParsePrivateKey(pemText, passphrase)
	return err
}

// normalizePEM 把用户粘贴的私钥整理成 x/crypto/ssh 认得的形状。
func normalizePEM(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "\ufeff") // UTF-8 BOM
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}
