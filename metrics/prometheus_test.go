package metrics

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/metrics/meter"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func TestBusyHealthIsVisibleAtShutdown(t *testing.T) {
	for _, mode := range []string{"initial", "periodic", "late", "joined", "late-joined"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls int
				u := &plugin.MonitoredResource{Resource: plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}, Probe: func(ctx context.Context) error {
					calls++
					if mode == "periodic" && calls == 1 {
						return nil
					}
					if strings.HasPrefix(mode, "late") {
						<-ctx.Done()
						time.Sleep(time.Millisecond)
					}
					if strings.HasSuffix(mode, "joined") {
						return errors.Join(plugin.ErrBusy, context.DeadlineExceeded)
					}
					return plugin.ErrBusy
				}}
				b := app.New(app.Options{HealthInterval: time.Second, HealthTimeout: time.Second, HealthPolicies: map[string]app.HealthPolicy{"storage": app.Critical}})
				job := plugin.Job("worker", nil, func(plugin.Scope) plugin.StartFunc {
					return func(_ context.Context, g plugin.Tasks) error {
						return g.Loop("hold", func(w plugin.Work) error { <-w.Intake.Done(); return nil })
					}
				})
				if err := b.Use(plugin.Fixed("storage", plugin.Spec{Mode: plugin.ModeEnabled, New: func() plugin.Unit { return u }}), job); err != nil {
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
				var wantTimeouts uint64
				if strings.HasPrefix(mode, "late") || strings.HasSuffix(mode, "joined") {
					wantTimeouts = 1
				}
				if h.ProbeTimeouts != wantTimeouts || h.ProbeRunning || h.ProbeUnfinished || len(s.Blockers) != 1 || s.Blockers[0].Reason != plugin.ErrBusy.Error() {
					t.Fatalf("health=%+v blockers=%+v", h, s.Blockers)
				}
				if strings.HasSuffix(mode, "joined") && !errors.Is(h.Err, context.DeadlineExceeded) {
					t.Fatal(h.Err)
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

func TestUnfinishedHealthAtShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var calls int
		u := &plugin.MonitoredResource{
			Resource: plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }},
			Probe: func(context.Context) error {
				calls++
				if calls == 1 {
					return nil
				}
				close(started)
				<-release
				return nil
			},
		}
		b := app.New(app.Options{
			HealthInterval: time.Second, HealthTimeout: time.Second, ShutdownTimeout: 4 * time.Second,
			HealthPolicies: map[string]app.HealthPolicy{"storage": app.Critical},
		})
		var r *app.Runtime
		job := plugin.Job("worker", nil, func(plugin.Scope) plugin.StartFunc {
			return func(_ context.Context, g plugin.Tasks) error {
				return g.Loop("wait", func(w plugin.Work) error {
					select {
					case <-started:
						r.RequestStop(nil)
					case <-w.Intake.Done():
					}
					return nil
				})
			}
		})
		if err := b.Use(plugin.Fixed("storage", plugin.Spec{Mode: plugin.ModeEnabled, New: func() plugin.Unit { return u }}), job); err != nil {
			t.Fatal(err)
		}
		var err error
		r, err = b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		err = r.Run(t.Context())
		s := r.Snapshot()
		close(release)
		synctest.Wait()
		h := s.Health["storage"]
		if !errors.Is(err, app.ErrBusy) || s.Resources["storage"] != app.Protected || h.Healthy || h.LastHealthyAt.IsZero() ||
			!h.ProbeRunning || !h.ProbeUnfinished || h.ProbeTimeouts != 1 || h.ErrorCode != "TIMEOUT" {
			t.Fatalf("err=%v resource=%s health=%+v", err, s.Resources["storage"], h)
		}
		if after := r.Snapshot().Health["storage"]; after.ProbeRunning || !after.ProbeUnfinished || after.Healthy || after.ProbeTimeouts != 1 {
			t.Fatalf("late completion changed diagnosis: %+v", after)
		}
		var buf strings.Builder
		if err := WritePrometheus(&buf, s); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			`plugin_healthy{plugin="storage"} 0`,
			`plugin_probe_running{plugin="storage"} 1`,
			`plugin_probe_unfinished{plugin="storage"} 1`,
			`plugin_probe_timeouts_total{plugin="storage"} 1`,
		} {
			if !strings.Contains(buf.String(), want) {
				t.Fatalf("missing %s\n%s", want, buf.String())
			}
		}
	})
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

func TestPendingFirstProbeHasNoHealthVerdict(t *testing.T) {
	var out strings.Builder
	if err := WritePrometheus(&out, app.Snapshot{
		Health:   map[string]app.HealthStatus{"storage": {ProbeRunning: true}},
		Inflight: map[string]int{"storage": 0},
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), `plugin_healthy{plugin="storage"}`) || !strings.Contains(out.String(), `plugin_probe_running{plugin="storage"} 1`) {
		t.Fatal(out.String())
	}
}

func TestPrometheus(t *testing.T) {
	var out strings.Builder
	err := WritePrometheus(&out, app.Snapshot{
		Degraded: true, Health: map[string]app.HealthStatus{"worker": {Err: errors.New("private details")}}, Tasks: map[string]int{"worker": 2},
		Components: meter.Snapshot{"retries_total": {Value: 3, Counter: true}, "queue_depth": {Value: 2}},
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
		"# TYPE component_retries_total counter", "component_retries_total 3",
		"# TYPE component_queue_depth gauge", "component_queue_depth 2",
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

func TestExtensionMetricNames(t *testing.T) {
	var out strings.Builder
	err := WritePrometheus(&out, app.Snapshot{Components: meter.Snapshot{"ok\napp_ready": {Value: 1}}})
	if err == nil || strings.Contains(out.String(), "component_ok") {
		t.Fatal(err, out.String())
	}
}
