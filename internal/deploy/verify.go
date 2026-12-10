package deploy

import (
	"context"
	"fmt"
	"strings"

	"deploytool/internal/sshx"
)

// verifyRemoteJar 校验远端上的 jar 是不是本地传上去的那一个。
//
// 两层校验：
//
//  1. 大小 —— SFTP stat 直接读。比以前的 `ls -lh` 少起一个远端进程，
//     拿到的还是精确字节数（ls 给的是 "12M"，不是 12582912）。
//  2. 校验和 —— 远端算 sha256（没装就 md5），跟本地算出来的比。
//     **大小一样但内容被截断/损坏的情况，只有校验和能发现。**
//
// 只重启 / 回滚没有本地副本可比（want 为零值），这时只做第 1 层。
//
// 返回 false = 远端这个文件和本地那份**对不上**（大小或校验和不对）。
// 调用方据此决定要不要停下来：传坏了还接着启动，起不来是必然的。
func verifyRemoteJar(ctx context.Context, conn *sshx.Conn, remoteJar string, want sshx.Digest, wantSize int64,
	log Logger, step, totalSteps int) bool {

	logf := func(level, format string, a ...any) {
		log(level, fmt.Sprintf(format, a...))
	}

	fi, err := conn.Stat(remoteJar)
	if err != nil {
		logf("warn", "[%d/%d] 远程文件校验未通过：%v", step, totalSteps, err)
		return false
	}
	remoteSize := fi.Size()

	if wantSize > 0 && remoteSize != wantSize {
		logf("err", "[%d/%d] 远程文件大小对不上：本地 %d 字节，远端 %d 字节 —— 传输可能被截断",
			step, totalSteps, wantSize, remoteSize)
		return false
	}
	logf("ok", "[%d/%d] 服务器文件确认：%s（%d 字节）", step, totalSteps, remoteJar, remoteSize)

	// 没有本地副本（只重启 / 回滚）→ 到这儿就够了。
	if want.SHA256 == "" && want.MD5 == "" {
		return true
	}

	algo, sum, err := conn.RemoteChecksumCtx(ctx, remoteJar, probeExecTimeout)
	if err != nil {
		logf("warn", "[%d/%d] 远端算不了校验和（%v），只比对了文件大小", step, totalSteps, err)
		return true
	}
	if !want.Match(algo, sum) {
		logf("err", "[%d/%d] 校验和不一致：远端 %s %s —— 传过去的文件和本地不是同一个，请重试",
			step, totalSteps, algo, sum)
		return false
	}
	logf("ok", "[%d/%d] 校验和一致（%s %s…）", step, totalSteps, algo, strings.ToLower(sum[:8]))
	return true
}
