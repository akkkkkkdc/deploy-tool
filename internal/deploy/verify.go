package deploy

import (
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
// 校验不过**不中断部署**：远端这个 jar 也可能是用户自己放的，
// 以前的行为也只是记一条 warn。这里保持一致，只是把话说清楚。
func verifyRemoteJar(conn *sshx.Conn, remoteJar string, want sshx.Digest, wantSize int64,
	log Logger, step, totalSteps int) {

	logf := func(level, format string, a ...any) {
		log(level, fmt.Sprintf(format, a...))
	}

	fi, err := conn.Stat(remoteJar)
	if err != nil {
		logf("warn", "[%d/%d] 远程文件校验未通过：%v", step, totalSteps, err)
		return
	}
	remoteSize := fi.Size()

	if wantSize > 0 && remoteSize != wantSize {
		logf("err", "[%d/%d] 远程文件大小对不上：本地 %d 字节，远端 %d 字节 —— 传输可能被截断",
			step, totalSteps, wantSize, remoteSize)
		return
	}
	logf("ok", "[%d/%d] 服务器文件确认：%s（%d 字节）", step, totalSteps, remoteJar, remoteSize)

	// 没有本地副本（只重启 / 回滚）→ 到这儿就够了。
	if want.SHA256 == "" && want.MD5 == "" {
		return
	}

	algo, sum, err := conn.RemoteChecksum(remoteJar)
	if err != nil {
		logf("warn", "[%d/%d] 远端算不了校验和（%v），只比对了文件大小", step, totalSteps, err)
		return
	}
	if !want.Match(algo, sum) {
		logf("err", "[%d/%d] 校验和不一致：远端 %s %s —— 传过去的文件和本地不是同一个，请重试",
			step, totalSteps, algo, sum)
		return
	}
	logf("ok", "[%d/%d] 校验和一致（%s %s…）", step, totalSteps, algo, strings.ToLower(sum[:8]))
}
