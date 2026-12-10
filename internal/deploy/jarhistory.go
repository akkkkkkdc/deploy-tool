package deploy

import (
	"context"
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

// jarHistoryCurrent 记着「当前跑着的这一版是哪个历史文件」。
//
// 为什么需要它：回滚**不删历史**，所以不加标记的话，
// 「回滚到上一版」第二次点下去还是回到同一个文件 ——
// 界面上看着像按钮没生效。标记出当前这一版，
// 界面才能挑「比当前更旧的那一版」，一次回退一格。
//
// **只留 1 个历史版本**（jarHistoryKeep = 1）时，能退的只有一格：
// 再往前就没有更早的版本了，界面会明说「已经是最早的一版了」。
//
// 这个文件名不在 <jar 名>.* 的匹配范围内，不会被保留数量的修剪误删。
const jarHistoryCurrent = ".current"

// currentVersionFile 读当前版本标记（没有就是空串）。
func currentVersionFile(conn *sshx.Conn, dir string) string {
	data, err := conn.ReadFile(sshx.JoinRemote(dir, jarHistoryDir+"/"+jarHistoryCurrent), 256)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// markCurrentVersion 记下「现在跑的是哪个历史版本」。
func markCurrentVersion(conn *sshx.Conn, dir, version string) error {
	return conn.WriteFile(sshx.JoinRemote(dir, jarHistoryDir+"/"+jarHistoryCurrent), version)
}

// clearCurrentVersion 抹掉标记 —— 新的 jar 装上去之后，当前这一版不再是历史版本。
func clearCurrentVersion(conn *sshx.Conn, dir string) {
	_ = conn.RemoveFile(sshx.JoinRemote(dir, jarHistoryDir+"/"+jarHistoryCurrent))
}

// archiveRemoteJar 把远端现有的 jar 存一份进历史目录，并修剪旧版本。
//
// 返回**还原点**：也就是「刚才跑着的那个 jar」现在存在哪个历史文件里。
// 自动回滚靠它 —— 部署失败时要把远端换回的就是这一个文件。
//
// 三种返回：
//
//   - ("", nil)     —— 远端还没有这个 jar（第一次部署）。没有可回滚的东西。
//   - (版本名, nil) —— 备份好了。版本名可以直接喂给 restoreRemoteJar。
//   - ("", err)    —— 备份失败。
//
// 当前跑的这一版已经在历史里时（上次是回滚回去的）**不再备一份** ——
// 否则历史里会出现两个一模一样的文件，版本列表看着像乱了。
// 这时返回的就是那个已有的历史文件名（还原点不变）。
//
// 失败**不阻塞部署**（调用方只记一条 warn）：备份不上只是回滚会少一个版本，
// 不能因为它把整次部署搞黄。
func archiveRemoteJar(ctx context.Context, conn *sshx.Conn, dir, jarBase string) (string, error) {
	// 当前这一版已经在历史里 → 不用再备，清掉标记就行。
	if cur := currentVersionFile(conn, dir); cur != "" {
		if _, err := conn.Stat(sshx.JoinRemote(dir, jarHistoryDir+"/"+cur)); err == nil {
			clearCurrentVersion(conn, dir)
			return cur, nil
		}
		// 标记指向的文件没了（被保留数量修剪掉了）→ 当作没有标记。
		clearCurrentVersion(conn, dir)
	}

	// 文件名里的时间戳是 10 位 unix 秒，同位数下字典序 == 数值序，
	// 所以 sort -r 就是「新的在前」。
	//
	// 脚本最后 echo 出备份出来的文件名 —— 调用方需要知道还原点是哪一条。
	script := archiveScript(jarBase)

	out, err := conn.ExecCaptureCtx(ctx, "cd "+shQuote(dir)+" && "+script, probeExecTimeout)
	if err != nil {
		return "", fmt.Errorf("%v（远端输出：%s）", err, strings.TrimSpace(out))
	}
	// 远端还没有这个 jar 时脚本 exit 0 且什么都不输出 → 没有还原点。
	name := lastNonEmptyLine(out)
	if name == "" {
		return "", nil
	}
	if !validHistoryName(name) {
		return "", fmt.Errorf("远端返回的历史版本名不合法：%s", name)
	}
	return name, nil
}

// archiveScript 备份历史 jar 的 shell 脚本。
//
// 抽成独立函数，是为了能**真的跑一遍**（见 shellscript_test.go）。
// 这段脚本是拼出来的字符串，界面上完全看不出来 ——
// 真服务器上炸的时候，用户只看到一句「回滚失败」，根本查不出是哪一环坏了。
func archiveScript(jarBase string) string {
	return fmt.Sprintf(`set -e
_dir=%s
_name=%s."$(date +%%s)"
mkdir -p "$_dir"
if [ ! -f %s ]; then exit 0; fi
cp -p %s "$_dir/$_name"
ls -1 "$_dir"/%s.* 2>/dev/null | sort -r | tail -n +%d | while read -r _f; do rm -f -- "$_f"; done
echo "$_name"`,
		shQuote(jarHistoryDir),
		shQuote(jarBase),
		shQuote(jarBase),
		shQuote(jarBase),
		shQuote(jarBase),
		jarHistoryKeep+1)
}

// lastNonEmptyLine 取最后一行非空文本。
func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(strings.TrimRight(lines[i], "\r"))
		if t != "" {
			return t
		}
	}
	return ""
}

// validHistoryName 历史版本名是否合法。
//
// 版本名会拼进远端路径，必须挡住命令注入：只允许文件名该有的字符。
func validHistoryName(v string) bool {
	if v == "" {
		return false
	}
	if strings.ContainsAny(v, "/\\'\"`$;&|<>()\n\r\t ") {
		return false
	}
	return !strings.Contains(v, "..")
}

// restoreScript 把历史里的某个版本换回当前 jar 位置的 shell 脚本。
//
// 和 archiveScript 一样抽出来，是为了能在真 shell 里跑一遍。
func restoreScript(jarBase, version string) string {
	src := jarHistoryDir + "/" + version
	return fmt.Sprintf(`set -e
[ -f %s ] || { echo "历史版本不存在：%s"; exit 1; }
# 中间那个临时文件用点开头的名字：
# 它落在**部署目录**里（不在 .dt-history 里），所以不会跟历史版本的
# <jar>.* 通配撞上；但点开头也不会被谁误当成一个 jar。
# 失败时也要清掉 —— 否则 cp 写一半会在部署目录里留一个半截 jar。
_tmp=.dt-restore-tmp.$$
trap 'rc=$?; rm -f -- "$_tmp"; exit $rc' EXIT
cp -f %s "$_tmp"
mv -f "$_tmp" %s
echo ok`,
		shQuote(src), version,
		shQuote(src), shQuote(jarBase))
}

// restoreRemoteJar 把历史里的某个版本换回当前 jar 位置。
//
// **先拷到临时文件再 mv**，不直接 cp 覆盖：cp 写一半被打断会在远端留下
// 半截 jar，下一次启动就跑这个坏包了。mv 在同一文件系统内是原子的。
//
// 历史条目**不删** —— 回滚之后还能再往前退一格。
// 换完之后记下「现在跑的是这一版」，界面才知道下一格该退到哪。
func restoreRemoteJar(ctx context.Context, conn *sshx.Conn, dir, jarBase, version string) error {
	v := strings.TrimSpace(version)
	if v == "" {
		return fmt.Errorf("没有指定要回滚到哪个版本")
	}
	// 版本名来自远端列表，但仍然要挡住命令注入：只允许文件名该有的字符。
	if !validHistoryName(v) {
		return fmt.Errorf("历史版本名不合法：%s", v)
	}
	script := restoreScript(jarBase, v)

	out, err := conn.ExecCaptureCtx(ctx, "cd "+shQuote(dir)+" && "+script, probeExecTimeout)
	if err != nil {
		return fmt.Errorf("%v（远端输出：%s）", err, strings.TrimSpace(out))
	}
	// 标记写不上不算失败 —— 回滚本身已经成功了。
	_ = markCurrentVersion(conn, dir, v)
	return nil
}

// ListRemoteJarVersions 列出远端历史里这个 jar 的所有版本，**新的在前**。
//
// Current 为 true 的那个是「当前跑着的这一版」——
// 界面挑「上一版」时要跳过它。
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

	out, err := conn.ExecCaptureCtx(context.Background(), "cd "+shQuote(dir)+" && "+script, probeExecTimeout)
	if err != nil && strings.TrimSpace(out) == "" {
		return nil, fmt.Errorf("读取远端历史版本失败: %w", err)
	}

	cur := currentVersionFile(conn, dir)
	// 空切片而不是 nil —— nil 序列化成 JSON 的 null，
	// 前端 versions.length 会直接抛异常。
	versions := []JarVersion{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		parts := strings.Split(strings.TrimSpace(line), "\t")
		if len(parts) != 3 || parts[0] == "" {
			continue
		}
		mtime, _ := strconv.ParseInt(parts[1], 10, 64)
		size, _ := strconv.ParseInt(parts[2], 10, 64)
		versions = append(versions, JarVersion{
			File:      parts[0],
			MtimeUnix: mtime,
			Size:      size,
			Current:   parts[0] == cur,
		})
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i].MtimeUnix > versions[j].MtimeUnix })
	return versions, nil
}
