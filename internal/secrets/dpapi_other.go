//go:build !windows

package secrets

import "fmt"

// 非 Windows 平台暂不支持 DPAPI，仅保留旧版 Fernet 的解密能力，
// 便于在开发机上读取历史数据。
func protect(plain string) (string, error) {
	return "", fmt.Errorf("当前平台不支持 DPAPI")
}

func unprotect(b64 string) (string, error) {
	return "", fmt.Errorf("当前平台不支持 DPAPI")
}
