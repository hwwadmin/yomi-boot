package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hwwadmin/yomi-boot/web/httptestutil"
)

func testCORSConfig() CORSConfig {
	return CORSConfig{
		AllowOrigins: []string{"*"},
		AllowMethods: []string{"GET", "POST"},
		AllowHeaders: []string{"Content-Type"},
	}
}

func newCORSEngine(cfg CORSConfig, hit *bool) *httptestutil.Mux {
	r := httptestutil.New()
	r.Use(CORS(cfg))
	r.HandleFunc("/x", func(w http.ResponseWriter, req *http.Request) {
		if hit != nil {
			*hit = true
		}
		w.WriteHeader(http.StatusOK)
	})
	return r
}

func TestMiddleware_PreflightOptionsReturns204WithCORSHeaders(t *testing.T) {
	hit := false
	r := newCORSEngine(testCORSConfig(), &hit)

	req := httptest.NewRequest(http.MethodOptions, "/x", nil)
	req.Header.Set("Origin", "https://app.example")
	req.Header.Set("Access-Control-Request-Method", "POST")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("预检状态 = %d，期望 204", w.Code)
	}
	if hit {
		t.Fatal("预检不应进入后续处理")
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("Allow-Origin = %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Methods"); got != "GET, POST" {
		t.Fatalf("Allow-Methods = %q", got)
	}
	if got := w.Header().Get("Access-Control-Allow-Headers"); got != "Content-Type" {
		t.Fatalf("Allow-Headers = %q", got)
	}
}

func TestMiddleware_PlainOptionsReachesHandler(t *testing.T) {
	hit := false
	r := newCORSEngine(testCORSConfig(), &hit)

	req := httptest.NewRequest(http.MethodOptions, "/x", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if !hit {
		t.Fatal("普通 OPTIONS 应进入后续处理")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("普通 OPTIONS 状态 = %d，期望后续处理的 200", w.Code)
	}
}

func TestMiddleware_OptionsWithoutOriginReachesHandler(t *testing.T) {
	hit := false
	r := newCORSEngine(testCORSConfig(), &hit)

	req := httptest.NewRequest(http.MethodOptions, "/x", nil)
	req.Header.Set("Access-Control-Request-Method", "POST")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if !hit || w.Code != http.StatusOK {
		t.Fatalf("没有 Origin 的 OPTIONS 不应当作预检: hit=%v code=%d", hit, w.Code)
	}
}

func TestValidate_RejectsBadConfig(t *testing.T) {
	t.Parallel()

	if err := (CORSConfig{MaxAge: -1}).Validate(); err == nil {
		t.Fatal("负数 MaxAge 应失败")
	}
	if err := (CORSConfig{AllowOrigins: []string{"*", "https://a.example"}}).Validate(); err == nil {
		t.Fatal("* 与其他来源并存应失败")
	}
	if err := (CORSConfig{AllowOrigins: []string{"https://a.example"}}).Validate(); err != nil {
		t.Fatalf("单一来源应通过: %v", err)
	}
}

func TestMiddleware_DisabledAndOriginBranches(t *testing.T) {
	disabled := false
	hit := false
	r := newCORSEngine(CORSConfig{MiddlewareEnabled: &disabled}, &hit)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if !hit {
		t.Fatal("关闭中间件时应继续后续处理")
	}

	cred := CORSConfig{
		AllowOrigins:     []string{"*"},
		AllowCredentials: true,
		AllowMethods:     []string{"GET"},
		AllowHeaders:     []string{"X-Request"},
	}
	r = newCORSEngine(cred, nil)
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Origin", "https://app.example")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example" {
		t.Fatalf("凭证通配应回显 Origin，实际 %q", got)
	}
	if w.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatal("应允许凭证")
	}

	specific := CORSConfig{AllowOrigins: []string{"https://ok.example"}, MaxAge: 12}
	r = newCORSEngine(specific, nil)
	req = httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Origin", "https://ok.example")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://ok.example" {
		t.Fatalf("允许来源应回显，实际 %q", got)
	}
	if w.Header().Get("Access-Control-Max-Age") != "12" {
		t.Fatalf("MaxAge = %q", w.Header().Get("Access-Control-Max-Age"))
	}

	req = httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Origin", "https://no.example")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("未允许来源不应回显，实际 %q", got)
	}

	if isPreflight(nil) {
		t.Fatal("nil 请求不是预检")
	}
	if isOriginAllowed("", []string{"https://ok.example"}) {
		t.Fatal("空 Origin 不应允许")
	}
	if isOriginAllowed("https://ok.example", []string{"https://other.example"}) {
		t.Fatal("不在列表中的 Origin 不应允许")
	}
}
