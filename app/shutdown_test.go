package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/web/httpserver"
)

func TestHungWorkerAndHTTP(t *testing.T) {
	t.Run("independent", func(t *testing.T) { checkHungWorker(t) })
	t.Run("after", func(t *testing.T) { checkHungWorker(t, "listener") })
}

func checkHungWorker(t *testing.T, after ...string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	srv := &http.Server{}
	defer func() { _ = srv.Close() }()
	handler := plugin.Fixed("routes", plugin.Value(httpserver.Handler, nil, func(context.Context, plugin.Scope) (http.Handler, error) { return http.NotFoundHandler(), nil }, nil))
	spec := httpserver.Spec(nil)
	spec.New = func() plugin.Unit {
		return &httpserver.Listener{Server: srv, Listen: func(context.Context, string, string) (net.Listener, error) { return ln, nil }}
	}
	var rt *Runtime
	release := make(chan struct{})
	defer close(release)
	blocking := unit("independent-worker", &testUnit{start: func(g plugin.Tasks) error {
		return g.Loop("blocked", func(w plugin.Work) error {
			done, ok := w.Admit()
			if !ok {
				panic("not admitted")
			}
			defer done()
			rt.RequestStop(nil)
			<-release
			return nil
		})
	}}, after...)
	rt = build(t, Options{ShutdownTimeout: 240 * time.Millisecond}, handler, plugin.Fixed("listener", spec), blocking)

	err = rt.Run(t.Context())

	snapshot := rt.Snapshot()
	if !errors.Is(err, ErrBusy) || !slices.Equal(snapshot.Busy, []string{"independent-worker"}) || snapshot.Tasks["listener"] != 0 {
		t.Fatal(err, snapshot)
	}
	for _, phase := range []string{"drain.idle", "stop.tasks"} {
		if !slices.ContainsFunc(snapshot.History, func(h PhaseResult) bool {
			return h.PluginID == "independent-worker" && h.Phase == phase && h.Outcome == WaitTimeout
		}) {
			t.Fatalf("missing %s: %+v", phase, snapshot.History)
		}
	}
	rebound, err := net.Listen("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("listener leaked: %v", err)
	}
	_ = rebound.Close()
}

func TestJoinedCancellation(t *testing.T) {
	for _, join := range []bool{true, false} {
		cause := errors.New("final commit failed")
		var rt *Runtime
		rt = build(t, Options{}, workerUnit("consumer", &testUnit{start: func(g plugin.Tasks) error {
			return g.Loop("read", func(w plugin.Work) error {
				rt.RequestStop(nil)
				if join {
					return errors.Join(w.Intake.Err(), cause)
				}
				return cause
			})
		}}))
		err := rt.Run(t.Context())
		if rt.Snapshot().State != Failed || !errors.Is(err, cause) {
			t.Fatal(join, err)
		}
	}
}

type failingStop struct {
	*testUnit
	fail error
}

func (u *failingStop) Stop(context.Context) error { return u.fail }

func TestCleanupProtectsOnlyUncertainResources(t *testing.T) {
	for _, mode := range []string{"stop-error", "close-busy", "close-panic"} {
		var rt *Runtime
		var closed atomic.Bool
		var self atomic.Bool
		rootKey := capability.Define[int]("db")
		db := plugin.Fixed("db", plugin.Value(rootKey, nil, func(context.Context, plugin.Scope) (int, error) { return 1, nil }, func(context.Context, int) error { closed.Store(true); return nil }))
		u := &failingStop{testUnit: &testUnit{start: func(g plugin.Tasks) error {
			return g.Loop("task", func(plugin.Work) error { rt.RequestStop(nil); return nil })
		}, close: func() error {
			self.Store(true)
			if mode == "close-busy" {
				return ErrBusy
			}
			if mode == "close-panic" {
				panic("cleanup interrupted")
			}
			return nil
		}}}
		if mode == "stop-error" {
			u.fail = errors.New("flush failed after all tasks joined")
		}
		rt = build(t, Options{}, db, plugin.Fixed("worker", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Requires: []capability.Port{rootKey.Port()}, New: func() plugin.Unit { return u }}))
		err := rt.Run(t.Context())
		snap := rt.Snapshot()
		if mode == "stop-error" {
			if !errors.Is(err, u.fail) || !closed.Load() || !self.Load() || len(snap.Busy) > 0 {
				t.Fatal(mode, snap)
			}
		} else {
			if !errors.Is(err, ErrBusy) || closed.Load() || !self.Load() || len(snap.Blockers) != 2 || !slices.Equal(snap.Blockers[0].Chain, []string{"worker", "db"}) {
				t.Fatal(mode, snap)
			}
			snap.Blockers[0].Chain[0] = "modified"
			if rt.Snapshot().Blockers[0].Chain[0] != "worker" {
				t.Fatal("shared blocker chain")
			}
			if mode == "close-panic" {
				pe, ok := errors.AsType[*PanicError](err)
				if !ok || len(pe.Stack) == 0 || snap.History[len(snap.History)-1].ErrorCode != "PANIC" {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestValidationPanic(t *testing.T) {
	type opts struct{ Enabled bool }
	path := filepath.Join(t.TempDir(), "demo.yml")
	if err := os.WriteFile(path, []byte("foo: {enabled: true}"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(Options{ConfigPath: path})
	if err := b.Section(func() config.Section {
		return config.NewSection("foo", &opts{}, func(_ *opts, c *config.Config) error { _ = config.MustSection[opts](c, "dependency"); return nil })
	}); err != nil {
		t.Fatal(err)
	}
	_, err := b.Build(t.Context())
	if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "foo") || !strings.Contains(err.Error(), "dependency") {
		t.Fatal(err)
	}
}

type (
	contextSource struct{}
	boundKey      struct{}
)

func (u *contextSource) BindContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, boundKey{}, "inherited")
}

func TestAfterDoesNotBindContext(t *testing.T) {
	var rt *Runtime
	key := capability.Define[capability.ContextBinder]("binder")
	provider := plugin.Fixed("provider", plugin.Value(key, nil, func(context.Context, plugin.Scope) (capability.ContextBinder, error) { return &contextSource{}, nil }, nil))
	owner := workerUnit("owner", &testUnit{start: func(g plugin.Tasks) error {
		return g.Loop("loop", func(w plugin.Work) error {
			if w.Active.Value(boundKey{}) != nil {
				return errors.New("After inherited context")
			}
			rt.RequestStop(nil)
			return nil
		})
	}}, "provider")
	rt = build(t, Options{}, provider, owner)
	if err := rt.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestCancellationWhileStartingRetainsFailure(t *testing.T) {
	cause := errors.New("checkpoint failed")
	for _, panicDuringCheck := range []bool{false, true} {
		var r *Runtime
		r = build(t, Options{AllowNoEntry: true}, unit("job", &testUnit{check: func(ctx context.Context) error {
			r.RequestStop(nil)
			<-ctx.Done()
			if panicDuringCheck {
				panic(ctx.Err())
			}
			return errors.Join(ctx.Err(), cause)
		}}))
		err := r.Run(t.Context())
		if panicDuringCheck {
			if _, ok := errors.AsType[*PanicError](err); !ok {
				t.Fatal(err)
			}
		} else if !errors.Is(err, cause) {
			t.Fatal(err)
		}
	}
}

func TestBusySignalsAcrossStages(t *testing.T) {
	flush := errors.New("flush")
	for _, tc := range []struct {
		name                     string
		drain, task, stop, close error
		hasStop, busy            bool
		want                     error
	}{
		{name: "drain", drain: ErrBusy, busy: true, want: ErrBusy},
		{name: "confirmed", drain: ErrBusy, hasStop: true},
		{name: "mixed", drain: errors.Join(ErrBusy, flush), hasStop: true, busy: true, want: flush},
		{name: "task", task: ErrBusy, hasStop: true, busy: true, want: ErrTaskExited},
		{name: "stop", stop: ErrBusy, hasStop: true, busy: true, want: ErrBusy},
		{name: "local timeout", stop: context.DeadlineExceeded, hasStop: true, want: context.DeadlineExceeded},
		{name: "joined cancel", stop: errors.Join(context.Canceled, flush), hasStop: true, want: flush},
		{name: "close timeout", close: context.DeadlineExceeded, want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rt *Runtime
			var closed atomic.Bool
			key := capability.Define[int]("db")
			db := plugin.Fixed("db", plugin.Value(key, nil, func(context.Context, plugin.Scope) (int, error) { return 1, nil }, func(context.Context, int) error { closed.Store(true); return nil }))
			u := &testUnit{start: func(g plugin.Tasks) error {
				return g.Loop("reader", func(plugin.Work) error { rt.RequestStop(nil); return tc.task })
			}, drain: func() error { return tc.drain }, close: func() error { return tc.close }}
			worker := plugin.Fixed("worker", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Requires: []capability.Port{key.Port()}, New: func() plugin.Unit {
				if tc.hasStop {
					return &failingStop{testUnit: u, fail: tc.stop}
				}
				return u
			}})
			rt = build(t, Options{}, db, worker)
			err := rt.Run(t.Context())
			s := rt.Snapshot()
			if !errors.Is(err, tc.want) || errors.Is(err, ErrBusy) != tc.busy || errors.Is(s.Err, ErrBusy) != tc.busy || (len(s.Busy) > 0) != tc.busy || closed.Load() == tc.busy {
				t.Fatalf("closed=%t err=%v busy=%v", closed.Load(), err, s.Busy)
			}
			if tc.name == "confirmed" {
				if !slices.ContainsFunc(s.History, func(h PhaseResult) bool { return h.Phase == "drain" && h.Failed && h.Recovered }) || s.Resources["worker"] != Released || s.Resources["db"] != Released || len(s.Shutdown.Stages) != 3 || s.Shutdown.FinishedAt.IsZero() || s.Shutdown.Remaining <= 0 {
					t.Fatal(s)
				}
			}
			if len(s.TaskDetails) != 1 {
				t.Fatal(s.TaskDetails)
			}
			task := s.TaskDetails[0]
			if task.PluginID != "worker" || task.Name != "reader" || task.StartedAt.IsZero() || task.FinishedAt.Before(task.StartedAt) || (task.State == TaskFailed) != (tc.task != nil) || !errors.Is(task.Err, tc.task) {
				t.Fatal(task)
			}
		})
	}
}

func TestDistinguishInterruptedAndSkippedHooks(t *testing.T) {
	r := build(t, Options{}, unit("a", &testUnit{}))
	n := r.nodes[0]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	err := r.call(ctx, n, "start", func() error { cancel(); <-release; return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	err = r.call(ctx, n, "close", func() error { panic("must not run") })
	h := r.Snapshot().History
	if !errors.Is(err, context.Canceled) || len(h) != 2 || h[0].Outcome != HookInterrupted || h[1].Outcome != HookNotStarted {
		t.Fatal(h)
	}
}

func TestLateDrainHistory(t *testing.T) {
	for _, tc := range []struct {
		name      string
		result    error
		code      string
		recovered bool
		resource  ResourceState
	}{
		{"success", nil, "", false, Released},
		{"confirmed busy", ErrBusy, "RESOURCE_BUSY", true, Released},
		{"flush failed", errors.New("flush"), "PHASE_FAILED", false, Released},
		{"mixed", errors.Join(ErrBusy, errors.New("flush")), "RESOURCE_BUSY", false, Protected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var r *Runtime
				u := &testUnit{
					start: func(g plugin.Tasks) error {
						return g.Loop("job", func(plugin.Work) error { r.RequestStop(nil); return nil })
					},
					drain: func() error { time.Sleep(2100 * time.Millisecond); return tc.result },
				}
				var events []Event
				r = build(t, Options{ShutdownTimeout: 4 * time.Second, Observer: func(e Event) {
					if strings.HasPrefix(e.Phase, "drain") {
						events = append(events, e)
					}
				}}, workerUnit("worker", &failingStop{testUnit: u}))
				err := r.Run(t.Context())
				synctest.Wait()
				if len(events) != 2 || events[0].Outcome != HookInterrupted || events[1].Outcome != HookReturnedLate || !errors.Is(events[1].Err, tc.result) {
					t.Fatalf("drain events: %+v", events)
				}
				s := r.Snapshot()
				if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrBusy) != (tc.resource == Protected) {
					t.Fatalf("unexpected shutdown: %v", err)
				}
				var phases []PhaseResult
				for _, h := range s.History {
					if strings.HasPrefix(h.Phase, "drain") {
						phases = append(phases, h)
					}
				}
				if len(phases) != 2 || phases[0].Outcome != HookInterrupted || phases[0].ErrorCode != "TIMEOUT" || phases[0].Recovered ||
					phases[1].Phase != "drain.late" || phases[1].Outcome != HookReturnedLate || phases[1].ErrorCode != tc.code || phases[1].Recovered != tc.recovered ||
					phases[1].Duration != 2100*time.Millisecond || phases[1].Failed != (tc.result != nil) {
					t.Fatalf("drain history: %+v", phases)
				}
				if s.Resources["worker"] != tc.resource {
					t.Fatal(s.Resources)
				}
			})
		})
	}
}

func TestPendingHookAndTaskShareStopDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var r *Runtime
		u := &testUnit{
			start: func(g plugin.Tasks) error {
				return g.Loop("slow", func(plugin.Work) error {
					r.RequestStop(nil)
					<-release
					return nil
				})
			},
			drain: func() error { <-release; return nil },
			close: func() error { t.Error("closed a protected unit"); return nil },
		}
		r = build(t, Options{ShutdownTimeout: 4 * time.Second, Observer: func(Event) {}}, workerUnit("worker", u))
		err := r.Run(t.Context())
		s := r.Snapshot()
		close(release)
		synctest.Wait()
		after := r.Snapshot()
		if after.Resources["worker"] != Protected || after.Phases["worker"] != s.Phases["worker"] || len(after.History) != len(s.History)+1 ||
			after.History[len(s.History)].Outcome != HookReturnedLate || !errors.Is(after.Err, ErrBusy) {
			t.Fatalf("late completion changed final state or was lost: %+v", after)
		}
		if !errors.Is(err, ErrBusy) || !errors.Is(err, context.DeadlineExceeded) || s.Resources["worker"] != Protected || s.Shutdown.Elapsed != 3*time.Second {
			t.Fatalf("err=%v resource=%v elapsed=%v", err, s.Resources, s.Shutdown.Elapsed)
		}
		if len(s.Blockers) != 2 || s.Blockers[0].Phase != "stop.pending" || s.Blockers[1].Phase != "stop.tasks" {
			t.Fatalf("blockers: %+v", s.Blockers)
		}
	})
}
