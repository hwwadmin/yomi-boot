package token_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/token"
	"github.com/hwwadmin/yomi-boot/internal/httptestutil"
)

// TestMiddleware_DisabledPassesThrough 验证中间件关闭时直接放行
func TestMiddleware_DisabledPassesThrough(t *testing.T) {
	cfg := token.Config{MiddlewareEnabled: false}

	router := httptestutil.New()
	router.Use(token.Middleware(nil, cfg))
	router.HandleFunc("GET /ping", func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("中间件关闭时应直接放行, got=%d", w.Code)
	}
}

// TestMiddleware_RequiresToken 验证启用时无 Token 拒绝请求
func TestMiddleware_RequiresToken(t *testing.T) {
	cfg := token.Config{
		MiddlewareEnabled: true,
		TokenTTLMinutes:   60,
		StorePrefix:       "test",
	}

	router := httptestutil.New()
	router.Use(token.Middleware(nil, cfg))
	router.HandleFunc("GET /ping", func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code == http.StatusNoContent {
		t.Fatal("中间件启用且无 Token 时不应放行")
	}
}

func TestAnonymousPathUsesServeMuxSegments(t *testing.T) {
	cfg := token.Config{MiddlewareEnabled: true, SkipValidatePaths: []string{"/公开", "/docs/index"}}
	h := token.Middleware(nil, cfg)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		path      string
		anonymous bool
	}{
		{"/公开", true},
		{"/docs/index", true},
		{"/docs%2Findex", false},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if (rec.Code == http.StatusNoContent) != tc.anonymous {
			t.Errorf("%s: status=%d", tc.path, rec.Code)
		}
	}
}
