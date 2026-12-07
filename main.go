// 一键部署工具 —— Go + Wails v2 (WebView2) 桌面应用
//
// 相比旧版 PyQt6 + PyInstaller 方案：
//   - 启动：约 1.4s -> 约 0.3~0.5s（Go 原生二进制 + 系统自带 WebView2）
//   - 体积：约 87MB -> 约 10MB（单文件，无 Python 运行时）
//   - 界面：Qt Widgets -> 现代 Web UI，可精确控制排版与密度
package main

import (
	"context"
	"embed"
	"fmt"
	"os"
	"strings"

	"deploytool/internal/tray"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

// windowClassName 是本进程专属的窗口类名。
//
// 必须带 PID：FindWindowW 按类名查找，若不带 PID 会匹配到上一个尚未销毁的
// 同名窗口（上一实例被 kill 后窗口可能还残留几十毫秒），导致提前显示打错窗口。
var windowClassName = fmt.Sprintf("DeployToolWindow_%d", os.Getpid())

// allowMultiInstance 允许同时跑多份（默认不允许）。
//
// 设 DEPLOYTOOL_MULTI=1 即可放开。只给界面核对用 —— 核对时程序跑在私有桌面上，
// 用户自己那份可能正开着：新实例会因为抢不到单实例互斥量而直接退出，
// 私有桌面上根本看不到窗口，核对就成了「什么都没发生」。
func allowMultiInstance() bool {
	v := strings.TrimSpace(os.Getenv("DEPLOYTOOL_MULTI"))
	return v != "" && v != "0"
}

func main() {
	benchLog("main() 进入")

	// 单实例：双击手抖点出两下时，第二份不要再开一个窗口，
	// 把已有的那个叫到前台然后自己退出。
	//
	// allowMultiInstance 是给界面核对用的逃生口：核对时程序跑在私有桌面上，
	// 而用户自己那份可能正开着（互斥量被占住 → 新实例直接退出 → 窗口根本不出现，
	// 还会顺手把用户正在用的窗口顶到前台）。只在显式设了环境变量时才放开。
	if !allowMultiInstance() && !ensureSingleInstance() {
		benchLog("已有实例在运行，退出")
		return
	}

	app := NewApp()

	// 系统托盘：图标 + 右键菜单（显示主窗口 / 部署历史 / 退出），
	// 部署完成时还会弹一个通知气泡。
	//
	// 托盘只是「窗口最小化之后还能找回程序」的兜底，
	// **不是**关窗口的归宿 —— 点 X 是真的退出程序（见下面的 HideWindowOnClose）。
	trayOK := tray.Start(tray.Options{
		Tooltip:  "一键部署 —— Java 微服务部署工具",
		OnShow:   app.ShowMainWindow,
		OnHistory: app.OpenHistoryFromTray,
		OnQuit:   app.QuitFromTray,
	})
	benchLog("系统托盘启动：%v", trayOK)

	// 提前显示窗口：WebView2 的 Chromium 浏览器进程拉起需要约 500~900ms（实测，
	// 且与页面内容无关），而 Wails 要等页面加载完才 ShowWindow，
	// 这段时间用户屏幕上什么都没有，主观感受就是「双击后卡住不动」。
	// 这里先把窗口框架显示出来（背景色与前端一致，不会白屏闪烁），
	// 内容随后由 WebView2 填入同一个窗口。
	showWindowEarly(windowClassName, 13, 17, 23)

	err := wails.Run(&options.App{
		Title:     "一键部署工具",
		Width:     1380,
		Height:    880,
		MinWidth:  1024,
		MinHeight: 640,

		// 点 X = 真的退出程序。
		//
		// 12-07 上午做的是「关窗口 = 收进托盘」，用户当天下午改成
		// 「点 X 就是真的关闭程序」—— 收进托盘会让人以为程序没了，
		// 还得再去托盘里找。
		//
		// 部署进行中仍然拦一下（见下面的 OnBeforeClose）：
		// 正在跑的部署被静默杀掉，远端会停在中间态，日志也全丢。
		HideWindowOnClose: false,

		AssetServer: &assetserver.Options{
			Assets: assets,
			// dist 里的 .js/.css 以 .gz 形式嵌入（见 frontend/scripts/gzip-assets.mjs），
			// 这里在进程内解压后交给 WebView2 —— 响应与压缩前完全一致。
			Middleware: gzipMiddleware(assets),
		},

		// 与前端 --bg token 保持一致，避免加载瞬间的白色闪烁
		BackgroundColour: &options.RGBA{R: 13, G: 17, B: 23, A: 255},

		Windows: &windows.Options{
			// 纯文本工具，关闭 GPU 加速可省掉 GPU 进程拉起的时间
			WebviewGpuIsDisabled: true,
			Theme:                windows.Dark,
			WindowClassName:      windowClassName,
		},

		OnStartup:  app.onStartup,
		OnShutdown: app.onShutdown,

		// 部署进行中关窗口要拦一下 —— 否则 onShutdown 会把正在跑的部署
		// 静默杀掉，远端停在中间态，日志也全丢。
		OnBeforeClose: func(ctx context.Context) bool {
			return app.ConfirmCloseIfRunning()
		},

		Bind: []interface{}{app},
	})
	tray.Stop()
	if err != nil {
		println("启动失败:", err.Error())
	}
}
