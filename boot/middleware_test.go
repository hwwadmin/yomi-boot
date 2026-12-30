package boot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/boot/transport/httpserver"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/component/core/router"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ids"
)

func buildHTTPProbe(t *testing.T, b *app.Builder) (*app.Runtime, *httptest.ResponseRecorder, error) {
	t.Helper()
	var r *app.Runtime
	resp := httptest.NewRecorder()
	job := plugin.Job("request", []plugin.Port{httpserver.Handler.Port()}, func(s plugin.Scope) plugin.StartFunc {
		handler := plugin.MustGet(s, httpserver.Handler)
		return func(_ context.Context, g plugin.Tasks) error {
			return g.Loop("send", func(w plugin.Work) error {
				defer r.RequestStop(nil)
				handler.ServeHTTP(resp, httptest.NewRequestWithContext(w.Active, "GET", "/probe", nil))
				return nil
			})
		}
	})
	api := instanceAPI{name: "probe"}
	if err := b.Use(job, server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) {
		return server.Routing{Encoder: api, Registrars: []router.Registrar{api}}, nil
	})); err != nil {
		t.Fatal(err)
	}
	var err error
	r, err = b.Build(t.Context())
	return r, resp, err
}

func TestReplaceMiddlewareImplementationUsesOriginalDecision(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         bool
	}{
		{"default", "", true},
		{"on", "cors: {enabled: 'tRuE'}", true},
		{"off", "cors: {enabled: false}", false},
		{"no section", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := standard(t, 8082, "snowflake: {worker_id: 1}\n"+tc.config+"\n")
			if err := b.Remove("http.listen"); err != nil {
				t.Fatal(err)
			}
			if tc.name == "no section" {
				if err := b.RemoveSection("cors"); err != nil {
					t.Fatal(err)
				}
			}
			spec := server.Middleware(100, nil, func(plugin.Scope) func(http.Handler) http.Handler {
				return func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
						w.Header().Set("X-Custom", "active")
						next.ServeHTTP(w, req)
					})
				}
			})
			if err := b.ReplaceImplementation("http.cors", spec.New); err != nil {
				t.Fatal(err)
			}
			r, resp, err := buildHTTPProbe(t, b)
			if err != nil {
				t.Fatal(err)
			}
			if active := slices.Contains(r.Plan().Contributors[server.Layers.Port().Name()], "http.cors"); active != tc.want {
				t.Fatal(r.Plan())
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := r.Run(ctx); err != nil {
				t.Fatal(err)
			}
			if resp.Code != http.StatusOK || resp.Body.String() != "probe" || (resp.Header().Get("X-Custom") == "active") != tc.want {
				t.Fatal(resp.Code, resp.Body.String(), resp.Header())
			}
		})
	}
}

type (
	logKey  struct{}
	testLog struct{}
)

func (testLog) BindContext(ctx context.Context) context.Context {
	count, _ := ctx.Value(logKey{}).(int)
	return context.WithValue(ctx, logKey{}, count+1)
}

func TestStandardPruningAndOrderedMiddleware(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	instance := startInstance(t, ctx, "lite", "UTC", func(b *app.Builder) {
		for _, id := range []string{"token", "httprecord"} {
			if err := b.Remove(id); err != nil {
				t.Fatal(err)
			}
		}
		for _, section := range []string{"token", "http_record", "cors"} {
			if err := b.RemoveSection(section); err != nil {
				t.Fatal(err)
			}
		}
		logger := plugin.Fixed("logger", plugin.Value(base.Log, nil, func(context.Context, plugin.Scope) (plugin.ContextBinder, error) { return testLog{}, nil }, nil))
		if err := b.Replace("logger", logger); err != nil {
			t.Fatal(err)
		}
		generator := plugin.Value(ids.Primary, nil, func(ctx context.Context, _ plugin.Scope) (snowflake.Generator, error) {
			if ctx.Value(logKey{}) != 1 {
				t.Error("lost preset context on replacement")
			}
			return constantID{}, nil
		}, nil)
		if err := b.ReplaceImplementation("snowflake", generator.New); err != nil {
			t.Fatal(err)
		}
		for _, item := range []struct {
			id    string
			order int
		}{{"third", 650}, {"first", 150}, {"second", 150}} {
			spec := server.Middleware(item.order, nil, func(plugin.Scope) func(http.Handler) http.Handler {
				return func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
						if req.Context().Value(logKey{}) != 1 {
							t.Error("missing or repeated context binding")
						}
						w.Header().Add("X-Layer", item.id)
						next.ServeHTTP(w, req)
					})
				}
			})
			if err := b.Use(plugin.Fixed(item.id, spec)); err != nil {
				t.Fatal(err)
			}
		}
	})
	plan := instance.r.Plan()
	layers := plan.Contributors[server.Layers.Port().Name()]
	for _, id := range []string{"http.cors", "http.token", "http.record"} {
		if slices.Contains(layers, id) {
			t.Fatalf("pruned layer still present %v", layers)
		}
	}
	client := http.Client{Timeout: 2 * time.Second}
	res, err := client.Get(instance.url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK || !slices.Equal(res.Header.Values("X-Layer"), []string{"first", "second", "third"}) {
		t.Fatal(res.StatusCode, res.Header)
	}
}
