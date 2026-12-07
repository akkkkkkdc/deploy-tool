// fakeserver —— 起一台假的 SSH 服务器，给「远端日志」做界面核对用。
//
// 用法：
//
//	fakeserver -root <演示目录> -seed <APPDATA 目录>
//
// -root  演示远端目录的根（默认用临时目录）。
//        会在 <root>/app 下搭出 logs/industry-error.log 等文件。
// -seed  要写入演示配置的 APPDATA 目录（可选）。
//        写了就会建一个指向本机的服务器 + 一个应用，
//        这样打开「远端日志」弹窗能看到真的内容。
//
// 这台服务器只认 deployer / s3cret，端口随机。
// 启动后会在标准输出打印端口和演示目录，进程退出即结束。
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"deploytool/internal/fakeserver"
	"deploytool/internal/store"
)

const (
	demoUser = "deployer"
	demoPass = "s3cret"
	demoPID  = 12345
)

func main() {
	root := flag.String("root", "", "demo 目录（默认用临时目录）")
	seed := flag.String("seed", "", "要写入演示配置的 APPDATA 目录（可选）")
	proj := flag.String("proj", "", "演示应用的「本地项目路径」（可选，用来核对分支选择）")
	branch := flag.String("branch", "", "演示应用已保存的分支（可选）")
	flag.Parse()

	base := *root
	if base == "" {
		tmp, err := os.MkdirTemp("", "deploy-tool-demo-")
		if err != nil {
			fmt.Fprintln(os.Stderr, "建临时目录失败:", err)
			os.Exit(1)
		}
		base = tmp
	}
	appDir := filepath.Join(base, "app")
	if err := buildDemoTree(appDir); err != nil {
		fmt.Fprintln(os.Stderr, "搭演示目录失败:", err)
		os.Exit(1)
	}

	srv, err := fakeserver.Start(base, demoPID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "起假服务器失败:", err)
		os.Exit(1)
	}
	defer srv.Close()

	if *seed != "" {
		if err := seedDemo(*seed, srv.Port(), appDir, *proj, *branch); err != nil {
			fmt.Fprintln(os.Stderr, "写演示配置失败:", err)
			os.Exit(1)
		}
	}

	fmt.Printf("PORT=%d\n", srv.Port())
	fmt.Printf("APPDIR=%s\n", appDir)
	fmt.Printf("ADDR=%s\n", srv.Addr())
	fmt.Printf("USER=%s\nPASS=%s\n", demoUser, demoPass)
	fmt.Println("READY")

	// 一直跑到被杀掉。
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
}

// buildDemoTree 搭出用户截图里那个形状的远端目录。
func buildDemoTree(appDir string) error {
	files := map[string]string{
		filepath.Join(appDir, "logs", "industry-error.log"):
			"2026-12-07 10:00:01 ERROR 应用启动失败\n" +
				"java.lang.NullPointerException: 参数为空\n" +
				"\tat com.industry.boot.Application.run(Application.java:42)\n" +
				"\tat com.industry.boot.Application.main(Application.java:19)\n" +
				"2026-12-07 10:00:02 WARN 正在重试\n" +
				"2026-12-07 10:00:03 ERROR 重试一次，还是不行\n",
		filepath.Join(appDir, "logs", "industry-success.log"):
			"2026-12-07 10:00:03 INFO 部署成功\n",
		filepath.Join(appDir, "logs", "industry-debug.log"):
			"2026-12-07 10:00:00 DEBUG 开始部署\n",
		// 按天滚动的历史日志（名字带日期）—— 跟用户真实服务器上一样，
		// 用来核对「默认只显示当前日志」这个行为。
		filepath.Join(appDir, "logs", "industry-error-2026-12-05.log"):
			"2026-12-05 10:00:01 ERROR 昨天的错误\n",
		// 这个归档塞了 500 行 —— 用来核对「右侧只显示最后 200 行」。
		filepath.Join(appDir, "logs", "bak", "industry-error.log.20241201"):
			longLog(500),
		filepath.Join(appDir, "application.pid"): "12345\n",
		filepath.Join(appDir, "deploy.txt"):        "部署记录\n",
		// 历史 jar —— 「回滚到指定版本」弹窗要能真的列出版本来。
		filepath.Join(appDir, ".dt-history", "industry.jar.1700000000"): "旧版本一",
		filepath.Join(appDir, ".dt-history", "industry.jar.1690000000"): "旧版本二",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// longLog 生成 n 行日志。
func longLog(n int) string {
	var sb strings.Builder
	for i := 1; i <= n; i++ {
		sb.WriteString(fmt.Sprintf("2024-12-01 09:%02d:%02d ERROR 老的错误 第 %d 行\n", i/60%60, i%60, i))
	}
	return sb.String()
}

// seedDemo 在指定的 APPDATA 下建演示配置。
func seedDemo(appdata string, port int, appDir, proj, branch string) error {
	// store.DataDir 读的是进程的环境变量，这里直接改。
	if err := os.Setenv("APPDATA", appdata); err != nil {
		return err
	}
	st, err := store.Open()
	if err != nil {
		return err
	}
	defer st.Close()

	srvID, err := st.SaveServer(store.Server{
		Name: "演示服务器", IP: "127.0.0.1", Port: port, Username: demoUser,
		ServerPath: appDir, Remark: "界面核对用的假服务器",
	}, store.ServerAuth{Password: demoPass})
	if err != nil {
		return err
	}
	_, err = st.SaveApp(store.App{
		ServerID: srvID, Name: "行业应用", JarName: "industry.jar", ShName: "start.sh",
		ServerPath: appDir, ProbeEnabled: true, ProbePort: 8080,
		LocalProjectPath: proj, Branch: branch,
	})
	return err
}
