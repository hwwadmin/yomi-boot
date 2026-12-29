package metrics

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func TestBusyHealthIsVisibleAtShutdown(t *testing.T) {
	for _, mode := range []string{"initial", "periodic", "late"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls int
				u := &plugin.MonitoredResource{Resource: plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}, Probe: func(ctx context.Context) error {
					calls++
					if mode == "periodic" && calls == 1 {
						return nil
					}
					if mode == "late" {
						<-ctx.Done()
						time.Sleep(time.Millisecond)
					}
					return plugin.ErrBusy
				}}
				b := app.New(app.Options{HealthInterval: time.Second, HealthTimeout: time.Second, HealthPolicies: map[string]app.HealthPolicy{"storage": app.Critical}})
				job := plugin.Job("worker", nil, func(plugin.Scope) plugin.StartFunc {
					return func(_ context.Context, g plugin.Tasks) error {
						return g.Loop("hold", func(w plugin.Work) error { <-w.Intake.Done(); return nil })
					}
				})
				if err := b.Use(plugin.Fixed("storage", plugin.Spec{Enabled: true, New: func() plugin.Unit { return u }}), job); err != nil {
					t.Fatal(err)
				}
				r, err := b.Build(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if err := r.Run(t.Context()); !errors.Is(err, plugin.ErrBusy) {
					t.Fatal(err)
				}
				s := r.Snapshot()
				h := s.Health["storage"]
				if s.Ready || s.Resources["storage"] != app.Protected || h.Healthy || !errors.Is(h.Err, plugin.ErrBusy) || h.ErrorCode != plugin.ErrBusy.Error() || h.CheckedAt.IsZero() || h.ChangedAt.IsZero() {
					t.Fatalf("state=%s resource=%s health=%+v", s.State, s.Resources["storage"], h)
				}
				if mode == "periodic" && (h.LastHealthyAt.IsZero() || !h.ChangedAt.After(h.LastHealthyAt)) {
					t.Fatal(h)
				}
				var buf strings.Builder
				if err := WritePrometheus(&buf, s); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(buf.String(), `plugin_healthy{plugin="storage"} 0`) {
					t.Fatal(buf.String())
				}
			})
		})
	}
}

func TestStartContractFailureIsRecordedOnce(t *testing.T) {
	events := make(chan app.Event, 2)
	b := app.New(app.Options{Observer: func(e app.Event) {
		if e.Phase == "start" {
			events <- e
		}
	}})
	if err := b.Use(plugin.Job("empty", nil, func(plugin.Scope) plugin.StartFunc {
		return func(context.Context, plugin.Tasks) error { return nil }
	})); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(t.Context()); !errors.Is(err, app.ErrContract) {
		t.Fatal(err)
	}
	snap := r.Snapshot()
	if snap.State != app.Failed || snap.Resources["empty"] != app.Released {
		t.Fatal(snap)
	}
	var starts int
	for _, p := range snap.History {
		if p.Phase == "start" {
			starts++
			if !p.Failed || p.ErrorCode != app.ErrContract.Error() || p.Outcome != app.HookReturned {
				t.Errorf("start result = %+v", p)
			}
		}
	}
	if starts != 1 {
		t.Errorf("got %d start results", starts)
	}
	select {
	case e := <-events:
		if !errors.Is(e.Err, app.ErrContract) || e.PluginID != "empty" {
			t.Errorf("start event = %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing start event")
	}
	var out strings.Builder
	if err := WritePrometheus(&out, snap); err != nil {
		t.Fatal(err)
	}
	const counter = `plugin_phase_failures_total{plugin="empty",phase="start"}`
	if strings.Count(out.String(), counter) != 1 || !strings.Contains(out.String(), counter+" 1\n") {
		t.Errorf("missing or repeated start failure in %s", out.String())
	}
}

func TestPrometheus(t *testing.T) {
	var out strings.Builder
	err := WritePrometheus(&out, app.Snapshot{
		Degraded: true, Health: map[string]app.HealthStatus{"worker": {Err: errors.New("private details")}}, Tasks: map[string]int{"worker": 2},
		Components: app.ComponentStats{KafkaRetries: 3, DBWaitTime: time.Second, OutboxWait: time.Minute, LockLosses: 2},
		Inflight:   map[string]int{"http": 1, "worker": 0},
		History:    []app.PhaseResult{{PluginID: "db", Phase: "init", Duration: time.Millisecond, Failed: true}},
		Busy: []string{
			"db",
			"worker",
		}, Err: errors.New("private details"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`consumer_retries_total{transport="kafka"} 3`,
		"db_pool_wait_seconds_total 1",
		"outbox_oldest_pending_seconds 60",
		"lock_losses_total 2",
		"app_ready 0", "app_degraded 1", `plugin_healthy{plugin="worker"} 0`, `app_tasks{plugin="worker"} 2`,
		"shutdown_unfinished_total 2",
		`app_inflight{plugin="http"} 1`, `plugin_phase_duration_seconds{plugin="db",phase="init"} 0.001`, `plugin_phase_failures_total{plugin="db",phase="init"} 1`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s: %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "private details") {
		t.Fatal("exported diagnostic data")
	}
}

type brokenWriter struct{ err error }

func (w brokenWriter) Write([]byte) (int, error) { return 0, w.err }
func TestPrometheusReturnsWriteFailure(t *testing.T) {
	cause := errors.New("connection closed")
	if err := WritePrometheus(brokenWriter{cause}, app.Snapshot{}); !errors.Is(err, cause) {
		t.Fatal(err)
	}
}

func TestRecoveredAndReleaseMetrics(t *testing.T) {
	var out strings.Builder
	err := WritePrometheus(&out, app.Snapshot{
		Inflight:  map[string]int{"worker": 0},
		History:   []app.PhaseResult{{PluginID: "worker", Phase: "drain", Failed: true, Recovered: true}},
		Resources: map[string]app.ResourceState{"worker": app.Released},
		Shutdown:  app.ShutdownStatus{Elapsed: time.Second, Stages: []app.StageTiming{{Stage: app.Draining, Elapsed: time.Second, Remaining: 2 * time.Second}}},
		Health:    map[string]app.HealthStatus{"worker": {LastHealthyAt: time.Unix(35, 0), ChangedAt: time.Unix(42, 0)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`plugin_phase_recovered_total{plugin="worker",phase="drain"} 1`, `plugin_resource_state{plugin="worker",state="released"} 1`, `shutdown_stage_remaining_seconds{stage="draining"} 2`, `plugin_health_changed_timestamp_seconds{plugin="worker"} 42`, `plugin_last_healthy_timestamp_seconds{plugin="worker"} 35`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %s", want)
		}
	}
}
