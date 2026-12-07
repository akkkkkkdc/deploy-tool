package deploy

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"deploytool/internal/sshx"
)

// 远端历史 jar 的目录名与保留数量见 deploy.go 的 jarHistoryDir / jarHistoryKeep。
//
// 布局：<部署目录>/.dt-history/<jar 名>.<unix 时间戳>
// 每次覆盖远端 jar 之前先把它拷进来一份，删掉超过保留数量的旧版本。

// archiveRemoteJar 把远端现有的 jar 存一份进历史目录，并修剪旧版本。
//
// 远端还没有这个 jar（第一次部署）时直接返回 nil —— 那不是错误。
//
// 失败**不阻塞部署**（调用方只记一条 warn）：备份不上只是回滚会少一个版本，
// 不能因为它把整次部署搞黄。
func archiveRemoteJar(conn *sshx.Conn, dir, jarBase string) error {
	// 文件名里的时间戳是 10 位 unix 秒，同位数下字典序 == 数值序，
	// 所以 sort -r 就是「新的在前」。
	script := fmt.Sprintf(`set -e
mkdir -p %s
if [ ! -f %s ]; then exit 0; fi
_ts=$(date +%%s)
cp -p %s %s/%s."$_ts"
ls -1 %s/%s.* 2>/dev/null | sort -r | tail -n +%d | while read -r _f; do rm -f -- "$_f"; done
echo ok`,
		shQuote(jarHistoryDir),
		shQuote(jarBase),
		shQuote(jarBase),
		shQuote(jarHistoryDir), shQuote(jarBase),
		shQuote(jarHistoryDir), shQuote(jarBase),
		jarHistoryKeep+1)

	out, err := conn.ExecCapture("cd " + shQuote(dir) + " && " + script)
	if err != nil {
		return fmt.Errorf("%v（远端输出：%s）", err, strings.TrimSpace(out))
	}
	return nil
}

// restoreRemoteJar 把历史里的某个版本换回当前 jar 位置。
//
// **先拷到临时文件再 mv**，不直接 cp 覆盖：cp 写一半被打断会在远端留下
// 半截 jar，下一次启动就跑这个坏包了。mv 在同一文件系统内是原子的。
//
// 历史条目**不删** —— 回滚之后还能再往前回滚。
func restoreRemoteJar(conn *sshx.Conn, dir, jarBase, version string) error {
	v := strings.TrimSpace(version)
	if v == "" {
		return fmt.Errorf("没有指定要回滚到哪个版本")
	}
	// 版本名来自远端列表，但仍然要挡住命令注入：只允许文件名该有的字符。
	if strings.ContainsAny(v, "/\\'\"`$;&|<>()\n\r\t ") || strings.Contains(v, "..") {
		return fmt.Errorf("历史版本名不合法：%s", v)
	}
	src := jarHistoryDir + "/" + v

	script := fmt.Sprintf(`set -e
[ -f %s ] || { echo "历史版本不存在：%s"; exit 1; }
cp -f %s %s.dt-restore-tmp
mv -f %s.dt-restore-tmp %s
echo ok`,
		shQuote(src), v,
		shQuote(src), shQuote(jarBase),
		shQuote(jarBase), shQuote(jarBase))

	out, err := conn.ExecCapture("cd " + shQuote(dir) + " && " + script)
	if err != nil {
		return fmt.Errorf("%v（远端输出：%s）", err, strings.TrimSpace(out))
	}
	return nil
}

// ListRemoteJarVersions 列出远端历史里这个 jar 的所有版本，**新的在前**。
//
// 历史目录不存在或一个版本都没有时返回空切片，不是错误 ——
// 「没有可回滚的版本」是正常状态，交给调用方去提示用户。
func ListRemoteJarVersions(conn *sshx.Conn, dir, jarBase string) ([]JarVersion, error) {
	// stat 的 -c 是 GNU 写法，-f 是 BSD/BusyBox 写法，两种都试。
	script := fmt.Sprintf(`set +e
for _f in %s/%s.*; do
  [ -f "$_f" ] || continue
  _m=$(stat -c %%Y "$_f" 2>/dev/null) || _m=$(stat -f %%m "$_f" 2>/dev/null) || _m=0
  _s=$(wc -c < "$_f" 2>/dev/null | tr -d ' ')
  case "$_m" in ''|*[!0-9]*) _m=0 ;; esac
  case "$_s" in ''|*[!0-9]*) _s=0 ;; esac
  printf '%%s\t%%s\t%%s\n' "${_f##*/}" "$_m" "$_s"
done`,
		shQuote(jarHistoryDir), shQuote(jarBase))

	out, err := conn.ExecCapture("cd " + shQuote(dir) + " && " + script)
	if err != nil && strings.TrimSpace(out) == "" {
		return nil, fmt.Errorf("读取远端历史版本失败: %w", err)
	}

	var versions []JarVersion
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) != 3 || parts[0] == "" {
			continue
		}
		mtime, _ := strconv.ParseInt(parts[1], 10, 64)
		size, _ := strconv.ParseInt(parts[2], 10, 64)
		versions = append(versions, JarVersion{File: parts[0], MtimeUnix: mtime, Size: size})
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i].MtimeUnix > versions[j].MtimeUnix })
	return versions, nil
}
