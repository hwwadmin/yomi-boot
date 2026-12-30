package examples_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/boot/transport/httpserver"
	"github.com/hwwadmin/yomi-boot/plugin"
	routerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/router"
)

var requests = plugin.Define[*atomic.Int64]("example.requests")

// 资源模板。每次 Init 创建新实例，所有借用者退出后再保存最终计数。
func counter(save func(context.Context, int64) error) plugin.Definition {
	return plugin.Fixed("counter", plugin.Value(requests, nil,
		func(context.Context, plugin.Scope) (*atomic.Int64, error) { return new(atomic.Int64), nil },
		func(ctx context.Context, n *atomic.Int64) error { return save(ctx, n.Load()) },
	))
}

// 中间件模板。只在绑定时读取 Scope，业务代码只持有声明的计数器。
func countRequests() plugin.Definition {
	return plugin.Fixed("http.count", server.Middleware(250, []plugin.Port{requests.Port()}, func(s plugin.Scope) func(http.Handler) http.Handler {
		n := plugin.MustGet(s, requests)
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				next.ServeHTTP(w, req)
				n.Add(1)
			})
		}
	}))
}

// Worker 模板。启动后做一次本地请求，放行后才开始，停机时等待请求返回。
func probe(stop func()) plugin.Definition {
	return plugin.Job("probe", []plugin.Port{httpserver.Handler.Port()}, func(s plugin.Scope) plugin.StartFunc {
		handler := plugin.MustGet(s, httpserver.Handler)
		return func(_ context.Context, g plugin.Tasks) error {
			return g.Loop("request", func(w plugin.Work) error {
				done, ok := w.AwaitAdmission()
				if !ok {
					return nil
				}
				defer done()
				resp := httptest.NewRecorder()
				handler.ServeHTTP(resp, httptest.NewRequestWithContext(w.Active, http.MethodGet, "/ready", nil))
				if resp.Code != http.StatusNoContent {
					return fmt.Errorf("probe returned HTTP %d", resp.Code)
				}
				stop()
				return nil
			})
		}
	})
}

func TestPluginTemplates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("http: {port: 8080}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := app.New(app.Options{ConfigPath: path})
	if err := b.Section(routerplugin.ConfigSection); err != nil {
		t.Fatal(err)
	}
	routes := server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) {
		return server.Routing{Middlewares: []func(http.Handler) http.Handler{func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/ready" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				next.ServeHTTP(w, req)
			})
		}}}, nil
	})
	var saved int64
	var r *app.Runtime
	if err := b.Use(
		probe(func() { r.RequestStop(nil) }),
		server.Engine(), routes, countRequests(),
		counter(func(_ context.Context, n int64) error { saved = n; return nil }),
	); err != nil {
		t.Fatal(err)
	}
	var err error
	r, err = b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err = r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if saved != 1 {
		t.Fatalf("saved %d requests, want 1", saved)
	}
}
