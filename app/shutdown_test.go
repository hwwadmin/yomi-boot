package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/task"
	"github.com/hwwadmin/yomi-boot/web/httpserver"
)

func TestHungWorkerAndHTTP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	srv := &http.Server{}
	defer func() { _ = srv.Close() }()
	srv.Handler = http.NotFoundHandler()
	listener := &httpserver.Listener{Server: srv, Listen: func(context.Context, string, string) (net.Listener, error) { return ln, nil }}
	var rt *Runtime
	release := make(chan struct{})
	defer close(release)
	blocking := unit("independent-worker", Hooks{Start: func(_ context.Context, g task.Group) error {
		return g.Loop("blocked", func(w task.Work) error {
			done, ok := w.Admit()
			if !ok {
				panic("not admitted")
			}
			defer done()
			rt.RequestStop(nil)
			<-release
			return nil
		})
	}})
	rt = build(t, Options{ShutdownTimeout: 240 * time.Millisecond}, workerUnit("listener", listenerHooks(listener)), blocking)

	err = rt.Run(t.Context())

	snapshot := rt.Snapshot()
	if !errors.Is(err, ErrBusy) || !protectedOnly(snapshot, "listener", "independent-worker") || snapshot.Tasks["listener"] != 0 {
		t.Fatal(err, snapshot)
	}
	for _, phase := range []string{"stop.idle", "stop.tasks"} {
		if !slices.ContainsFunc(snapshot.Blockers, func(b Blocker) bool {
			return b.Resource == "independent-worker" && b.Phase == phase && b.Reason == "TIMEOUT"
		}) {
			t.Fatal(snapshot)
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
		rt = build(t, Options{}, workerUnit("consumer", Hooks{Start: func(_ context.Context, g task.Group) error {
			return g.Loop("read", func(w task.Work) error {
				rt.RequestStop(nil)
				if join {
					return errors.Join(w.Intake.Err(), cause)
				}
				return cause
			})
		}}))
		err := rt.Run(t.Context())
		if rt.Snapshot().State != Stopped || !errors.Is(err, cause) {
			t.Fatal(join, err)
		}
	}
}

func TestCleanupDistinguishesFailureFromUncertainExit(t *testing.T) {
	for _, mode := range []string{"stop-error", "close-busy", "close-panic"} {
		var rt *Runtime
		var closed atomic.Bool
		var self atomic.Bool
		db := resourceUnit("db", func() error { closed.Store(true); return nil })
		var fail error
		u := Hooks{Stop: func(context.Context) error { return fail }, Start: func(_ context.Context, g task.Group) error {
			return g.Loop("task", func(task.Work) error { rt.RequestStop(nil); return nil })
		}, Close: func(context.Context) error {
			self.Store(true)
			if mode == "close-busy" {
				return ErrBusy
			}
			if mode == "close-panic" {
				panic("cleanup interrupted")
			}
			return nil
		}}
		if mode == "stop-error" {
			fail = errors.New("flush failed after all tasks joined")
		}
		worker := workerUnit("worker", u)
		rt = build(t, Options{}, db, worker)
		err := rt.Run(t.Context())
		snap := rt.Snapshot()
		if mode == "stop-error" {
			if !errors.Is(err, fail) || !closed.Load() || !self.Load() || len(snap.Blockers) > 0 {
				t.Fatal(mode, snap)
			}
		} else {
			if !errors.Is(err, ErrBusy) || closed.Load() || !self.Load() || len(snap.Blockers) != 1 ||
				snap.Blockers[0].Resource != "worker" || !protectedOnly(snap, "db", "worker") {
				t.Fatal(mode, snap)
			}
			snap.Blockers[0].Resource = "modified"
			if rt.Snapshot().Blockers[0].Resource != "worker" {
				t.Fatal("shared blocker slice")
			}
			if mode == "close-panic" {
				pe, ok := errors.AsType[*PanicError](err)
				if !ok || len(pe.Stack) == 0 || snap.Blockers[0].Reason != "PANIC" {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestSetupPanicRollsBackAcquiredResources(t *testing.T) {
	closed := false
	r := New(Options{}, func(_ context.Context, r *Runtime) error {
		r.Manage("db", Hooks{Close: func(context.Context) error { closed = true; return nil }})
		panic("invalid HTTP configuration")
	})
	err := r.Run(t.Context())
	if !errors.Is(err, ErrPhase) || !strings.Contains(err.Error(), "invalid HTTP configuration") || !closed {
		t.Fatal(err, r.Snapshot())
	}
}

type (
	contextSource struct{}
	boundKey      struct{}
)

func (u *contextSource) BindContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, boundKey{}, "inherited")
}

func TestBindIsLocalToResource(t *testing.T) {
	var rt *Runtime
	provider := unit("provider", Hooks{})
	provider.hooks.Bind = (&contextSource{}).BindContext
	owner := workerUnit("owner", Hooks{Start: func(_ context.Context, g task.Group) error {
		return g.Loop("loop", func(w task.Work) error {
			if w.Active.Value(boundKey{}) != nil {
				return errors.New("unrelated resource inherited context")
			}
			rt.RequestStop(nil)
			return nil
		})
	}})
	rt = build(t, Options{}, provider, owner)
	if err := rt.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestCancellationWhileStartingRetainsFailure(t *testing.T) {
	cause := errors.New("checkpoint failed")
	for _, panicDuringStart := range []bool{false, true} {
		var r *Runtime
		r = build(t, Options{}, workerUnit("job", Hooks{Start: func(ctx context.Context, _ task.Group) error {
			r.RequestStop(nil)
			<-ctx.Done()
			if panicDuringStart {
				panic(ctx.Err())
			}
			return errors.Join(ctx.Err(), cause)
		}}))
		err := r.Run(t.Context())
		if panicDuringStart {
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
		{name: "explicit busy", drain: ErrBusy, hasStop: true, busy: true, want: ErrBusy},
		{name: "normal", hasStop: true},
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
			db := resourceUnit("db", func() error { closed.Store(true); return nil })
			u := Hooks{Start: func(_ context.Context, g task.Group) error {
				return g.Loop("reader", func(task.Work) error { rt.RequestStop(nil); return tc.task })
			}, Drain: func(context.Context) error { return tc.drain }, Close: func(context.Context) error { return tc.close }}
			worker := workerUnit("worker", u)
			if tc.hasStop {
				worker.hooks.Stop = func(context.Context) error { return tc.stop }
			}
			rt = build(t, Options{}, db, worker)
			err := rt.Run(t.Context())
			s := rt.Snapshot()
			if !errors.Is(err, tc.want) || errors.Is(err, ErrBusy) != tc.busy ||
				errors.Is(s.Err, ErrBusy) != tc.busy || (len(s.Blockers) > 0) != tc.busy || closed.Load() == tc.busy {
				t.Fatalf("closed=%t err=%v busy=%v", closed.Load(), err, s.Blockers)
			}
			if tc.name == "normal" && (s.Resources["worker"] != Released || s.Resources["db"] != Released ||
				s.Shutdown.FinishedAt.IsZero() || s.Shutdown.Remaining <= 0) {
				t.Fatal(s)
			}
			if s.Tasks["worker"] != 0 || (tc.task != nil && !errors.Is(err, tc.task)) {
				t.Fatal(s)
			}
		})
	}
}

// 中断 Drain 后等它真正返回再 Stop，保留排空超时和迟到的错误。
func TestLateDrainResult(t *testing.T) {
	flush := errors.New("flush")
	for _, late := range []error{nil, ErrBusy, flush, errors.Join(ErrBusy, flush)} {
		synctest.Test(t, func(t *testing.T) {
			var r *Runtime
			var returned, stopped atomic.Bool
			r = build(t, Options{ShutdownTimeout: 4 * time.Second}, workerUnit("worker", Hooks{
				Start: func(_ context.Context, g task.Group) error {
					return g.Loop("job", func(task.Work) error { r.RequestStop(nil); return nil })
				},
				Drain: func(context.Context) error {
					time.Sleep(2100 * time.Millisecond)
					returned.Store(true)
					return late
				},
				Stop: func(context.Context) error {
					if !returned.Load() {
						t.Error("concurrent Stop")
					}
					stopped.Store(true)
					return nil
				},
			}))
			err := r.Run(t.Context())
			s := r.Snapshot()
			busy := errors.Is(late, ErrBusy)
			if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrBusy) != busy ||
				errors.Is(err, flush) != errors.Is(late, flush) || stopped.Load() == busy || (s.Resources["worker"] == Protected) != busy {
				t.Fatal(late, err, s)
			}
		})
	}
}

func TestPendingHookAndTaskShareStopDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var r *Runtime
		u := Hooks{
			Start: func(_ context.Context, g task.Group) error {
				return g.Loop("slow", func(task.Work) error {
					r.RequestStop(nil)
					<-release
					return nil
				})
			},
			Drain: func(context.Context) error { <-release; return nil },
			Close: func(context.Context) error { t.Error("closed a protected unit"); return nil },
		}
		r = build(t, Options{ShutdownTimeout: 4 * time.Second}, workerUnit("worker", u))
		err := r.Run(t.Context())
		s := r.Snapshot()
		close(release)
		synctest.Wait()
		after := r.Snapshot()
		if after.Resources["worker"] != Protected || after.Shutdown != s.Shutdown || !errors.Is(after.Err, ErrBusy) {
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

func TestBusyDrainProtectsEarlierQueues(t *testing.T) {
	var order []string
	r := New(Options{}, func(_ context.Context, r *Runtime) error {
		r.Manage("audit", Hooks{Drain: func(context.Context) error {
			order = append(order, "drain.audit")
			return nil
		}})
		r.Manage("records", Hooks{
			Entry: true,
			Start: func(_ context.Context, g task.Group) error {
				return g.Loop("writer", func(task.Work) error { r.RequestStop(nil); return nil })
			},
			Drain: func(context.Context) error {
				order = append(order, "drain.records")
				return ErrBusy
			},
			Stop: func(context.Context) error {
				order = append(order, "stop.records")
				return nil
			},
		})
		return nil
	})
	if err := r.Run(t.Context()); !errors.Is(err, ErrBusy) || !protectedOnly(r.Snapshot(), "records", "audit") || !slices.Equal(order, []string{"drain.records"}) {
		t.Fatal(err, order, r.Snapshot())
	}
}

func TestCloseTimeoutDoesNotResumeRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var r *Runtime
		r = build(t, Options{ShutdownTimeout: 4 * time.Second},
			resourceUnit("db", func() error { t.Error("closed protected db"); return nil }),
			resourceUnit("redis", func() error { <-release; return nil }),
			workerUnit("http", Hooks{Start: func(_ context.Context, g task.Group) error {
				return g.Loop("serve", func(task.Work) error { r.RequestStop(nil); return nil })
			}}))
		err := r.Run(t.Context())
		s := r.Snapshot()
		close(release)
		synctest.Wait()
		if !errors.Is(err, ErrBusy) || !errors.Is(err, context.DeadlineExceeded) || s.Shutdown.Elapsed != 4*time.Second {
			t.Fatal(err, s)
		}
		for _, snap := range []Snapshot{s, r.Snapshot()} {
			if snap.Resources["http"] != Released || !protectedOnly(snap, "db", "redis") ||
				len(snap.Blockers) != 1 || snap.Blockers[0].Resource != "redis" || snap.Blockers[0].Phase != "close" {
				t.Fatal(snap)
			}
		}
	})
}

// 常驻任务可以先退出，但所有入口交还最后一次准入后才能封闭队列。
func TestDrainWaitsForAllAdmissions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		httpDone, workerDone := make(chan func(), 1), make(chan func(), 1)
		entry := func(releases chan<- func()) Hooks {
			return Hooks{Entry: true, Start: func(_ context.Context, g task.Group) error {
				return g.Loop("serve", func(w task.Work) error {
					done, ok := w.Admit()
					if !ok {
						return errors.New("not admitted")
					}
					releases <- done
					<-w.Intake.Done()
					if _, ok := w.Admit(); ok {
						return errors.New("admitted after stop")
					}
					return nil
				})
			}}
		}
		drained := false
		r := New(Options{}, func(_ context.Context, r *Runtime) error {
			r.Manage("queue", Hooks{Drain: func(context.Context) error {
				drained = true
				return nil
			}})
			r.Manage("http", entry(httpDone))
			r.Manage("worker", entry(workerDone))
			return nil
		})
		go func() { _ = r.Run(t.Context()) }()
		finishHTTP, finishWorker := <-httpDone, <-workerDone
		r.RequestStop(nil)
		go finishHTTP()
		go finishHTTP()
		synctest.Wait()
		s := r.Snapshot()
		if drained || s.Inflight["http"] != 0 || s.Inflight["worker"] != 1 || s.Tasks["http"]+s.Tasks["worker"] != 0 {
			t.Fatal(drained, s)
		}
		finishWorker()
		if err := r.Wait(t.Context()); err != nil || !drained || r.Snapshot().Resources["queue"] != Released {
			t.Fatal(err, r.Snapshot())
		}
	})
}
