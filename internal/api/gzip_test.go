package api

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// gunzipBody 解压响应体（非 gzip 时原样返回）。
func gunzipBody(t *testing.T, r *httptest.ResponseRecorder) []byte {
	t.Helper()
	if r.Header().Get("Content-Encoding") != "gzip" {
		return r.Body.Bytes()
	}
	zr, err := gzip.NewReader(bytes.NewReader(r.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip 头无法解析: %v", err)
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("解压失败: %v", err)
	}
	return out
}

// TestGzip_LargeResponseRoundTrip 大响应走压缩时，**解压后内容必须与不压缩一致**。
//
// 只断言 Content-Encoding: gzip 是不够的 —— 头对了但内容坏了（漏 Flush、没删
// Content-Length 导致截断）同样是故障，而且更隐蔽。
//
// ⚠️ 本用例**曾经**用 `/api/tasks` 作载体，2026-10-22 起该路径按实测改为不压缩
// （gzip 比明文慢 2~9 倍，判据见 gzip.go 的 gzipExcludedContains）。但压缩**代码路径**
// 仍要守：`/api/agents` 等其余路径还在压，所以这里换一个仍参与压缩的大响应
// （回声路由）来验同一件事 —— 删掉本用例等于「任务路径不压了，压缩实现就没人守」。
func TestGzip_LargeResponseRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(GzipMiddleware())

	big := strings.Repeat(`{"k":"v","text":"中文负载"}`, 2000) // > gzipMinBytes 且可压缩
	r.GET("/api/echo", func(c *gin.Context) {
		c.String(http.StatusOK, big)
	})

	// 基线：不带 Accept-Encoding ⇒ 不压缩，拿它做内容对照。
	plain := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/echo", nil)
	r.ServeHTTP(plain, req)
	if enc := plain.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("未声明 Accept-Encoding 时不应压缩，got %q", enc)
	}

	w := httptest.NewRecorder()
	req, _ = http.NewRequest("GET", "/api/echo", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	r.ServeHTTP(w, req)

	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding=%q，want gzip", got)
	}
	// Vary 保证中间缓存不会把压缩版发给不支持的客户端。
	if v := w.Header().Get("Vary"); !strings.Contains(v, "Accept-Encoding") {
		t.Fatalf("Vary=%q，应含 Accept-Encoding", v)
	}
	// Content-Length 必须去掉：留着它是**未压缩**的长度，浏览器会按它截断。
	if cl := w.Header().Get("Content-Length"); cl != "" {
		t.Fatalf("压缩响应不应带 Content-Length（那是未压缩长度），got %q", cl)
	}
	// 体积必须真的变小。
	if w.Body.Len() >= plain.Body.Len() {
		t.Fatalf("压缩后 %d 字节不小于未压缩 %d 字节", w.Body.Len(), plain.Body.Len())
	}
	// 内容必须能被完整解出来，且与未压缩版逐字节相等。
	if got := gunzipBody(t, w); !bytes.Equal(got, plain.Body.Bytes()) {
		t.Fatalf("解压后内容与未压缩不一致（len %d vs %d）—— 漏 Flush 或截断都会这样",
			len(got), plain.Body.Len())
	}
}

// TestGzip_SkipsExcludedPaths 排除路径**绝不能被 gzip 包装**。
//
// 这几条漏编译了会静默出坏数据：/api/ws 是 101 握手、preview 是代理 + HTML 重写、
// file 是二进制透传（压缩会破坏 Range/ETag）。
func TestGzip_SkipsExcludedPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(GzipMiddleware())
	// 用回声路由模拟：只要能拿到请求，就说明中间件没有破坏这条链路。
	paths := []string{
		"/api/ws",
		"/api/tasks/abc/preview/",
		"/api/tasks/abc/preview/index.html",
		"/api/tasks/abc/file",
		"/preview/abc/index.html",
		// 任务接口不压缩（2026-10-22 实测：gzip 比明文慢 2~9 倍，见 gzip.go 的判据）。
		"/api/tasks",
		"/api/tasks/abc",
	}
	for _, p := range paths {
		r.GET(p, func(c *gin.Context) {
			c.String(http.StatusOK, strings.Repeat("payload-", 1000))
		})
	}
	for _, p := range paths {
		w := httptest.NewRecorder()
		req, _ := http.NewRequest("GET", p, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		r.ServeHTTP(w, req)
		if enc := w.Header().Get("Content-Encoding"); enc != "" {
			t.Errorf("%s 不应被压缩，got Content-Encoding=%q", p, enc)
		}
	}
}

// TestGzip_RespectsQZero `gzip;q=0` 是客户端**显式拒绝**（RFC 9110），必须不压。
func TestGzip_RespectsQZero(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(GzipMiddleware())
	r.GET("/big", func(c *gin.Context) { c.String(http.StatusOK, strings.Repeat("z", 2000)) })

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/big", nil)
	req.Header.Set("Accept-Encoding", "gzip;q=0")
	r.ServeHTTP(w, req)
	if enc := w.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("gzip;q=0 表示拒绝，不应压缩，got %q", enc)
	}
}

// TestGzip_ErrorResponsesPassthrough 非 2xx 不压缩（错误体很小，保持可读便于排查）。
func TestGzip_ErrorResponsesPassthrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(GzipMiddleware())
	r.GET("/missing", func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"error": strings.Repeat("e", 2000)})
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/missing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(w, req)
	if enc := w.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("404 不应压缩，got %q", enc)
	}
	if w.Code != http.StatusNotFound {
		t.Fatalf("status=%d", w.Code)
	}
}

// TestGzip_RedirectWithGzipPreserves3xx 回归：gin 的 c.Redirect 先以 -1 调 WriteHeader，
// gzip 包装必须像底层 responseWriter 一样忽略非正数 code，不能吞掉随后写入的 302。
// 真实影响：本机 bootstrap（/__host_bootstrap?token=）在带 Accept-Encoding: gzip 的
// 浏览器/客户端上会被写成 200，拿不到重定向与完成跳转。
func TestGzip_RedirectWithGzipPreserves3xx(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(GzipMiddleware())
	r.GET("/redir", func(c *gin.Context) {
		c.Redirect(http.StatusFound, "/target")
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/redir", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("status=%d, want 302; body=%q", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != "/target" {
		t.Fatalf("Location=%q, want /target", loc)
	}
}

// TestGzip_NoRoute404WithGzipPreserves404AndBody 回归：gin 的无路由 404/405 路径会在
// 中间件 c.Next() 返回后才写默认响应体（serveError）；gzip 中间件必须在收尾后恢复
// 原始 writer，否则响应体写入已收尾的 gzip 包装会产出截断流（客户端 200 + EOF）。
func TestGzip_NoRoute404WithGzipPreserves404AndBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(GzipMiddleware())
	r.GET("/exists", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/missing-path", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404; body=%q", w.Code, w.Body.String())
	}
	if enc := w.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("404 不应被 gzip 包装，got Content-Encoding=%q", enc)
	}
	if got := w.Body.String(); got != "404 page not found" {
		t.Fatalf("404 body=%q, want default 404 body", got)
	}
}
