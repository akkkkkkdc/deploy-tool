//go:build windows

package secrets

import (
	"encoding/base64"
	"fmt"
	"syscall"
	"unsafe"
)

var (
	crypt32                = syscall.NewLazyDLL("crypt32.dll")
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	procLocalFree          = kernel32.NewProc("LocalFree")
)

// appEntropy 作为 DPAPI 的附加熵，把密文绑定到本应用，
// 避免其它进程直接调用 CryptUnprotectData 复用这份密文。
var appEntropy = []byte("deploy-tool/v2/credential")

const cryptProtectUIForbidden = 0x01

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func newBlob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{cbData: uint32(len(b)), pbData: &b[0]}
}

func blobBytes(b dataBlob) []byte {
	if b.cbData == 0 || b.pbData == nil {
		return nil
	}
	return unsafe.Slice(b.pbData, int(b.cbData))
}

func protect(plain string) (string, error) {
	in := []byte(plain)
	inBlob := newBlob(in)
	entBlob := newBlob(appEntropy)

	var out dataBlob
	r, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0, // szDataDescr
		uintptr(unsafe.Pointer(&entBlob)),
		0, // pvReserved
		0, // pPromptStruct
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return "", fmt.Errorf("DPAPI 加密失败: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))

	return DPAPIPrefix + base64.StdEncoding.EncodeToString(blobBytes(out)), nil
}

func unprotect(b64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", fmt.Errorf("DPAPI 密文 base64 解码失败: %w", err)
	}
	inBlob := newBlob(raw)
	entBlob := newBlob(appEntropy)

	var out dataBlob
	r, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0, // ppszDataDescr
		uintptr(unsafe.Pointer(&entBlob)),
		0, // pvReserved
		0, // pPromptStruct
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return "", fmt.Errorf("DPAPI 解密失败（密文可能由其它账户或机器生成）: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))

	return string(blobBytes(out)), nil
}
