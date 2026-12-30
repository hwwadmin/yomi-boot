package examples_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/task"
)

func countRequests(n *atomic.Int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { next.ServeHTTP(w, req); n.Add(1) })
}

func TestSaveCounterAfterRequest(t *testing.T) {
	var saved int64
	r := app.New(app.Options{}, func(_ context.Context, r *app.Runtime) error {
		n := new(atomic.Int64)
		r.Manage("counter", app.Hooks{Close: func(context.Context) error { saved = n.Load(); return nil }})
		h := countRequests(n, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
		r.Manage("probe", app.Hooks{Entry: true, Start: func(_ context.Context, g task.Group) error {
			return g.Loop("request", func(w task.Work) error {
				done, ok := w.Admit()
				if !ok {
					return nil
				}
				defer done()
				resp := httptest.NewRecorder()
				h.ServeHTTP(resp, httptest.NewRequestWithContext(w.Active, http.MethodGet, "/ready", nil))
				if resp.Code != http.StatusNoContent {
					return fmt.Errorf("probe returned HTTP %d", resp.Code)
				}
				r.RequestStop(nil)
				return nil
			})
		}})
		return nil
	})
	if err := r.Run(t.Context()); err != nil || saved != 1 {
		t.Fatal(err, saved)
	}
}
