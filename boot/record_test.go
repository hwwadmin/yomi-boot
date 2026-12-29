package boot

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/boot/transport/httpserver"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/component/core/router"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
)

func TestRecordCollectionRole(t *testing.T) {
	for _, tc := range []struct {
		name, flags, change string
		wantError           bool
		wantRecords         int32
	}{
		{"default", "", "", false, 1},
		{"enabled", ", middleware_enabled: true", "", false, 1},
		{"disabled", ", middleware_enabled: false", "", false, 0},
		{"removed", "", "remove", true, 0},
		{"empty", "", "empty", true, 0},
		{"readded", ", middleware_enabled: true", "readd", true, 0},
		{"service only", ", middleware_enabled: false", "remove", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := standard(t, 8082, "snowflake: {worker_id: 1}\nhttp_record: {enabled: true, provider: memory"+tc.flags+"}\n")
			if err := b.Remove("http.listen"); err != nil {
				t.Fatal(err)
			}
			blank := plugin.Fixed("http.record", plugin.Spec{Enabled: true, New: func() plugin.Unit {
				return &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}
			}})
			switch tc.change {
			case "remove", "readd":
				if err := b.Remove("http.record"); err != nil {
					t.Fatal(err)
				}
				if tc.change == "readd" {
					if err := b.Use(blank.ActivatedBy("http_record.middleware_enabled")); err != nil {
						t.Fatal(err)
					}
				}
			case "empty":
				if err := b.Replace("http.record", blank); err != nil {
					t.Fatal(err)
				}
			}
			var received atomic.Int32
			h := plugin.Fixed("sink", plugin.Value(records.Handler, nil, func(context.Context, plugin.Scope) (accesslog.Handler, error) {
				return func(_ context.Context, record *accesslog.Record) accesslog.Result {
					if record.Path == "/probe" {
						received.Add(1)
					}
					return accesslog.HandleOK()
				}, nil
			}, nil))
			api := instanceAPI{name: "probe"}
			var r *app.Runtime
			var status int
			j := plugin.Job("request", []plugin.Port{httpserver.Handler.Port()}, func(s plugin.Scope) plugin.StartFunc {
				handler := plugin.MustGet(s, httpserver.Handler)
				return func(_ context.Context, g plugin.Tasks) error {
					return g.Loop("send", func(w plugin.Work) error {
						defer r.RequestStop(nil)
						resp := httptest.NewRecorder()
						handler.ServeHTTP(resp, httptest.NewRequestWithContext(w.Active, "GET", "/probe", nil))
						status = resp.Code
						return nil
					})
				}
			})
			if err := b.Use(j, h, server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) {
				return server.Routing{Encoder: api, Registrars: []router.Registrar{api}}, nil
			})); err != nil {
				t.Fatal(err)
			}
			var err error
			r, err = b.Build(t.Context())
			if tc.wantError {
				if !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "http_record.middleware_enabled") {
					t.Fatalf("wanted missing collection role, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			p := r.Plan()
			if p.Providers[records.Service.Port().Name()] == "" || slices.Contains(p.Contributors[server.Layers.Port().Name()], "http.record") != (tc.wantRecords == 1) {
				t.Fatal(p)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err = r.Run(ctx); err != nil {
				t.Fatal(err)
			}
			if status != 200 || received.Load() != tc.wantRecords {
				t.Fatalf("HTTP=%d handled=%d", status, received.Load())
			}
		})
	}
}
