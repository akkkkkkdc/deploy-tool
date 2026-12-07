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

func main() {
	benchLog("main() 进入")

	// 单实例：双击手抖点出两下时，第二份不要再开一个窗口，
	// 把已有的那个叫到前台然后自己退出。
	if !ensureSingleInstance() {
		benchLog("已有实例在运行，退出")
		return
	}

	app := NewApp()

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
	if err != nil {
		println("启动失败:", err.Error())
	}
}
