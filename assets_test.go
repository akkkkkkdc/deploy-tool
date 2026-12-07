package main

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// gz 把明文压成一个 .gz 字节片，给 fstest.MapFS 当素材。
func gz(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(body)); err != nil {
		t.Fatalf("gzip 写失败：%v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip 关闭失败：%v", err)
	}
	return buf.Bytes()
}

// TestGzipAssetsMiddleware 中间件的行为边界。
//
// 这条链路一旦写错，表现是「界面整个起不来」—— 白屏，没有 JS 错误提示，
// 只有跑整套 UIA 才看得出来。所以把四种分流都钉住：
// 命中 .gz 就解压自己写，其余一律交给默认处理器。
func TestGzipAssetsMiddleware(t *testing.T) {
	const js = "console.log('ok')"
	dist := fstest.MapFS{
		"assets/app.js.gz": &fstest.MapFile{Data: gz(t, js)},
		"assets/plain.css": &fstest.MapFile{Data: []byte("a{color:red}")},
		"index.html":       &fstest.MapFile{Data: []byte("<html></html>")},
	}

	// next 一律回 418，用来区分「中间件自己写了响应」还是「落到了默认处理器」
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	h := gzipAssetsMiddleware(dist)(next)

	cases := []struct {
		name     string
		method   string
		url      string
		wantCode int
		wantBody string
		wantCT   string
	}{
		{
			name: "命中 .gz：解压后原样给出", method: http.MethodGet, url: "/assets/app.js",
			wantCode: http.StatusOK, wantBody: js, wantCT: "text/javascript",
		},
		{
			name: "没有压缩版的 .css：交回默认处理器", method: http.MethodGet, url: "/assets/plain.css",
			wantCode: http.StatusTeapot,
		},
		{
			// Wails 要往 index.html 的 <head> 里插 runtime.js / ipc.js，绝不能被压缩
			name: "index.html：交回默认处理器", method: http.MethodGet, url: "/index.html",
			wantCode: http.StatusTeapot,
		},
		{
			name: "根路径：交回默认处理器", method: http.MethodGet, url: "/",
			wantCode: http.StatusTeapot,
		},
		{
			name: "/wails/ 下的脚本不碰", method: http.MethodGet, url: "/wails/ipc.js",
			wantCode: http.StatusTeapot,
		},
		{
			name: "非 GET 不碰", method: http.MethodPost, url: "/assets/app.js",
			wantCode: http.StatusTeapot,
		},
		{
			name:   "路径穿越被 path.Clean 归一后找不到 .gz，交回默认处理器",
			method: http.MethodGet, url: "/assets/../../etc/passwd.js",
			wantCode: http.StatusTeapot,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(c.method, c.url, nil))

			if rec.Code != c.wantCode {
				t.Fatalf("状态码 = %d，期望 %d", rec.Code, c.wantCode)
			}
			if c.wantBody != "" && rec.Body.String() != c.wantBody {
				t.Errorf("响应体 = %q，期望 %q", rec.Body.String(), c.wantBody)
			}
			if c.wantCT != "" && !strings.HasPrefix(rec.Header().Get("Content-Type"), c.wantCT) {
				t.Errorf("Content-Type = %q，期望以 %q 开头", rec.Header().Get("Content-Type"), c.wantCT)
			}
		})
	}
}

// TestGzipAssetsMiddlewareCache 同一个资源第二次请求走缓存，内容不能变。
func TestGzipAssetsMiddlewareCache(t *testing.T) {
	const js = "console.log('cached')"
	dist := fstest.MapFS{"assets/app.js.gz": &fstest.MapFile{Data: gz(t, js)}}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	h := gzipAssetsMiddleware(dist)(next)

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != js {
			t.Fatalf("第 %d 次请求：code=%d body=%q", i+1, rec.Code, rec.Body.String())
		}
	}
}

// TestGzipAssetsMiddlewareBrokenGz 压缩文件坏了要报 500，不能悄悄交给默认处理器
// 变成一个「资源 404」，那样排查起来会绕远路。
func TestGzipAssetsMiddlewareBrokenGz(t *testing.T) {
	dist := fstest.MapFS{"assets/app.js.gz": &fstest.MapFile{Data: []byte("这不是 gzip")}}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	h := gzipAssetsMiddleware(dist)(next)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，期望 500", rec.Code)
	}
}
