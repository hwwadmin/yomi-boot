package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hwwadmin/yomi-boot/web/httputil"
)

type registrarFunc func(func(string, http.HandlerFunc))

func (f registrarFunc) Routes(register func(string, http.HandlerFunc)) { f(register) }

func TestNewRouter_RegistersAndSkipsNil(t *testing.T) {
	hit := false
	engine, err := NewRouter("/api", []Registrar{
		nil,
		registrarFunc(func(register func(string, http.HandlerFunc)) {
			register("GET /ping", func(w http.ResponseWriter, req *http.Request) {
				hit = true
				w.WriteHeader(http.StatusNoContent)
			})
		}),
	}, []func(http.Handler) http.Handler{
		func(next http.Handler) http.Handler { return next },
	}, nil)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/ping", nil))
	if !hit || w.Code != http.StatusNoContent {
		t.Fatalf("hit=%v code=%d", hit, w.Code)
	}
}

func TestNewRouter_BadProxy(t *testing.T) {
	if _, err := NewRouter("", nil, nil, []string{"bad cidr"}); err == nil {
		t.Fatal("非法可信代理应失败")
	}
}

func TestMustNewRouter_BadProxyPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("非法可信代理 MustNewRouter 应 panic")
		}
	}()
	MustNewRouter("", nil, nil, []string{"bad cidr"})
}

func TestConfigEdges(t *testing.T) {
	if err := (Config{}).Validate(); err == nil {
		t.Fatal("端口小于等于 0 应失败")
	}
	if err := (Config{Port: 1, MaxRequestBodyBytes: -1}).Validate(); err == nil {
		t.Fatal("请求体上限为负应失败")
	}
	if err := (Config{Port: 1, RouterPrefix: " /api"}).Validate(); err == nil {
		t.Fatal("前缀含首尾空格应失败")
	}
	cfg := Config{Port: 8080, RouterPrefix: " /api "}
	if cfg.RouterPrefixClean() != "/api" {
		t.Fatalf("RouterPrefixClean = %q", cfg.RouterPrefixClean())
	}
	if cfg.ListenAddr() != ":8080" {
		t.Fatalf("ListenAddr = %q", cfg.ListenAddr())
	}
	if cfg.MaxRequestBodyBytesOrDefault() != defaultMaxRequestBodyBytes {
		t.Fatalf("默认请求体上限 = %d", cfg.MaxRequestBodyBytesOrDefault())
	}
	cfg.MaxRequestBodyBytes = 32
	if cfg.MaxRequestBodyBytesOrDefault() != 32 {
		t.Fatalf("请求体上限 = %d", cfg.MaxRequestBodyBytesOrDefault())
	}
}

func TestPrefixRetainsRedirectsAndPathValues(t *testing.T) {
	reg := registrarFunc(func(register func(string, http.HandlerFunc)) {
		register("GET /docs/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
		register("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(r.PathValue("id"))) })
		register("GET /jump", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		})
	})
	h, err := NewRouter("/api", []Registrar{reg}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path     string
		code     int
		location string
	}{
		{"/api?x=1", 307, "/api/?x=1"},
		{"/api/docs?q=1", 307, "/api/docs/?q=1"},
		{"/api/docs/", 204, ""},
		{"/api//docs/", 307, "/api/docs/"},
		{"/api/jump", 307, "/other"},
		{"/api/items/first%2Fsecond", 200, ""},
		{"/apix/docs/", 404, ""},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		original := r.URL.String()
		h.ServeHTTP(w, r)
		if w.Code != tc.code || w.Header().Get("Location") != tc.location || r.URL.String() != original {
			t.Errorf("%s: status=%d location=%s path=%s", tc.path, w.Code, w.Header().Get("Location"), r.URL)
		}
		if tc.code == 200 && w.Body.String() != "first/second" {
			t.Errorf("id=%q", w.Body.String())
		}
	}
}

func TestMiddlewareSeesRouteBeforeDispatch(t *testing.T) {
	for _, prefix := range []string{"", "/api"} {
		var pattern string
		api := registrarFunc(func(register func(string, http.HandlerFunc)) {
			register("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(r.PathValue("id")))
			})
		})
		observe := func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				pattern = httputil.Route(r)
				next.ServeHTTP(w, r)
			})
		}
		h, err := NewRouter(prefix, []Registrar{api}, []Middleware{observe}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			method, path, want string
			status             int
		}{
			{"GET", "/items/a%2Fb", prefix + "/items/{id}", http.StatusOK},
			{"GET", "/missing", "", http.StatusNotFound},
			{"POST", "/items/a", "", http.StatusMethodNotAllowed},
		} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(tc.method, prefix+tc.path, nil))
			if rec.Code != tc.status || pattern != tc.want || tc.status == http.StatusOK && rec.Body.String() != "a/b" {
				t.Errorf("%s %s%s: %d, pattern=%q, body=%s", tc.method, prefix, tc.path, rec.Code, pattern, rec.Body)
			}
		}
	}
}
