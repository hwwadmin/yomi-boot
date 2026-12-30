package boot

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hwwadmin/yomi-boot/traceid"
	"github.com/hwwadmin/yomi-boot/web"
	"github.com/hwwadmin/yomi-boot/web/router"
)

// 访问记录需要读取追踪号，业务中间件还应收到 Guard 设置的请求期限。
func TestMiddlewareOrder(t *testing.T) {
	var cfg Config
	cfg.CORS.AllowOrigins = []string{"https://client.example"}
	cfg.Log.Access.Enabled = new(false)
	var trace string
	afterTrace := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			trace = traceid.FromContext(req.Context())
			if _, ok := req.Context().Deadline(); ok {
				t.Error("访问记录应在 Guard 之前执行")
			}
			next.ServeHTTP(w, req)
		})
	}
	business := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if trace == "" || trace != traceid.FromContext(req.Context()) {
				t.Error("访问记录和业务中间件应共享追踪号")
			}
			if _, ok := req.Context().Deadline(); !ok {
				t.Error("业务中间件没有收到请求期限")
			}
			w.WriteHeader(http.StatusAccepted)
		})
	}
	routes := web.Routing{Middlewares: []router.Middleware{business}}
	listener, err := web.NewListener(cfg.HTTP.ToConfig(), routes, cfg.Middleware(afterTrace)...)
	if err != nil {
		t.Fatal(err)
	}

	preflight := httptest.NewRequest(http.MethodOptions, "/orders", nil)
	preflight.Header.Set("Origin", cfg.CORS.AllowOrigins[0])
	preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)
	out := httptest.NewRecorder()
	listener.Server.Handler.ServeHTTP(out, preflight)
	if out.Code != http.StatusNoContent || trace != "" || out.Header().Get(traceid.Traceparent) != "" {
		t.Fatalf("预检应在追踪之前结束，status=%d trace=%q", out.Code, trace)
	}

	out = httptest.NewRecorder()
	listener.Server.Handler.ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/orders", nil))
	if out.Code != http.StatusAccepted || trace == "" || out.Header().Get(traceid.Traceparent) != trace {
		t.Fatalf("status=%d trace=%q headers=%v", out.Code, trace, out.Header())
	}
}
