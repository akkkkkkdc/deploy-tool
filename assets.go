// 前端资源以 gzip 形式打进 exe，运行时解压后交给 WebView2。
//
// 省的是 exe 体积：dist 里的 JS+CSS 明文约 235KB，gzip 后约 63KB，
// 直接少掉约 170KB（占 15.4MB 的 1.1%）。
//
// 为什么不在响应头里带 Content-Encoding: gzip？
// 资源走的是 wails:// 自定义 scheme，Chromium 认不认自定义 scheme 上的
// Content-Encoding 没有保证；一旦不认，JS 就是一坨 gzip 二进制，整个界面起不来。
// 在进程内解压是 200KB 量级、1~2ms 的事，换来「和压缩前完全一样的响应」。
//
// 只拦 .js / .css：
//   - index.html 必须保持明文 —— Wails 要往它的 <head> 里插 /wails/runtime.js
//     和 /wails/ipc.js，压缩了就没法插。
//   - /wails/*.js 由 AssetServer 在更外层直接吐，到不了这个中间件；这里再加一道
//     前缀判断兜底。
package main

import (
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

// gzipMiddleware 把 embed 进来的 assets 变成中间件。
//
// 取不到 frontend/dist 就返回 nil —— nil 中间件等于完全走 Wails 默认链路，
// 界面照常能起，只是 exe 里存的是明文资源。
func gzipMiddleware(assets fs.FS) assetserver.Middleware {
	dist, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		return nil
	}
	return gzipAssetsMiddleware(dist)
}

// gzipAssetsMiddleware 返回一个只拦 .js / .css 的 AssetServer 中间件。
//
// dist 是已经 fs.Sub 到 frontend/dist 的文件系统（和默认处理器同一个根）。
// 命中 <path>.gz 就解压后自己写；没有压缩版就交给 next（默认处理器照旧处理，
// 要么有明文，要么 404）。
func gzipAssetsMiddleware(dist fs.FS) func(http.Handler) http.Handler {
	// 资源名带内容哈希，一次运行里每个文件只会请求一次；缓存只是省掉
	// 「用户按 F5」那一次重复解压，代价是一份 235KB 的内存。
	var cache sync.Map // path -> []byte（解压后的明文）

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || !isCompressibleAsset(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
			if name == "" || name == "." || strings.Contains(name, "..") {
				next.ServeHTTP(w, r)
				return
			}

			if v, ok := cache.Load(name); ok {
				writeAsset(w, name, v.([]byte))
				return
			}

			f, err := dist.Open(name + ".gz")
			if err != nil {
				// 没有压缩版：可能这个文件本来就压不动，留着明文
				next.ServeHTTP(w, r)
				return
			}
			defer f.Close()

			zr, err := gzip.NewReader(f)
			if err != nil {
				http.Error(w, "asset gzip 头损坏: "+name, http.StatusInternalServerError)
				return
			}
			raw, err := io.ReadAll(zr)
			zr.Close()
			if err != nil {
				http.Error(w, "asset gzip 数据损坏: "+name, http.StatusInternalServerError)
				return
			}

			cache.Store(name, raw)
			writeAsset(w, name, raw)
		})
	}
}

// isCompressibleAsset 只放行 build 产物里的 .js / .css。
func isCompressibleAsset(urlPath string) bool {
	if strings.HasPrefix(urlPath, "/wails/") {
		return false
	}
	switch path.Ext(urlPath) {
	case ".js", ".css":
		return true
	}
	return false
}

// writeAsset 写出解压后的明文。
//
// Content-Type 写死，不查 mime.TypeByExtension：Go 在 Windows 上会去读注册表
// HKEY_CLASSES_ROOT，.js 有可能被映射成 text/plain —— 模块脚本拿到非 JS 的
// MIME 会被 Chromium 直接拒绝执行。
func writeAsset(w http.ResponseWriter, name string, body []byte) {
	ct := "application/octet-stream"
	switch path.Ext(name) {
	case ".js":
		ct = "text/javascript; charset=utf-8"
	case ".css":
		ct = "text/css; charset=utf-8"
	}

	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
