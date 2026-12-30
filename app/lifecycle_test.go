package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func TestInterruptedStartSealsTasksBeforeRollback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resume := make(chan struct{})
		late := make(chan error, 1)
		job := plugin.Job("slow", nil, func(plugin.Scope) plugin.StartFunc {
			return func(ctx context.Context, g plugin.Tasks) error {
				<-ctx.Done()
				<-resume
				late <- g.Loop("late", func(plugin.Work) error { return nil })
				return nil
			}
		})
		r := build(t, Options{StartupTimeout: time.Second}, job)
		go func() { _ = r.Run(t.Context()) }()
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		close(resume)
		if err := <-late; !errors.Is(err, ErrState) {
			t.Fatalf("late registration = %v", err)
		}
		if err := r.Wait(t.Context()); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrContract) {
			t.Fatalf("timeout misclassified as missing task: %v", err)
		}
		s := r.Snapshot()
		if len(s.TaskDetails) != 0 || s.Resources["slow"] != Released {
			t.Fatal(s)
		}
	})
}

type onlyStop struct {
	*plugin.Resource
	drained, stopped, closed atomic.Bool
}

func (u *onlyStop) Drain(context.Context) error { u.drained.Store(true); return nil }
func (u *onlyStop) Stop(context.Context) error  { u.stopped.Store(true); return ErrBusy }

func TestLifecycleStopper(t *testing.T) {
	for _, starter := range []bool{false, true} {
		var r *Runtime
		u := &onlyStop{Resource: &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}}
		u.Release = func(context.Context) error { u.closed.Store(true); return nil }
		var obj plugin.Unit = u
		if starter {
			obj = &addedStart{u}
		}
		r = build(t, Options{}, unit("pool", obj), workerUnit("worker", &testUnit{start: func(g plugin.Tasks) error {
			return g.Loop("job", func(w plugin.Work) error { r.RequestStop(nil); return nil })
		}}))
		err := r.Run(t.Context())
		if !u.drained.Load() || !u.stopped.Load() || u.closed.Load() || !errors.Is(err, ErrBusy) || r.Snapshot().Resources["pool"] != Protected {
			t.Fatal(starter, err, r.Snapshot())
		}
	}
}

type addedStart struct{ *onlyStop }

func (u *addedStart) Start(context.Context, plugin.Tasks) error { return nil }

func TestLifecycleStartupBusy(t *testing.T) {
	for _, phase := range []string{"init", "start", "check", "task"} {
		var closed atomic.Bool
		key := capability.Define[int]("pool")
		pool := plugin.Fixed("pool", plugin.Value(key, nil, func(context.Context, plugin.Scope) (int, error) { return 1, nil }, func(context.Context, int) error { closed.Store(true); return nil }))
		u := &testUnit{}
		switch phase {
		case "init":
			u.init = func() error { return ErrBusy }
		case "start":
			u.start = func(plugin.Tasks) error { return ErrBusy }
		case "check":
			u.start = func(g plugin.Tasks) error {
				return g.Loop("wait", func(w plugin.Work) error { <-w.Intake.Done(); return nil })
			}
			u.check = func(context.Context) error { return ErrBusy }
		case "task":
			u.start = func(g plugin.Tasks) error { return g.Loop("read", func(plugin.Work) error { return ErrBusy }) }
		}
		r := build(t, Options{}, pool, plugin.Fixed("consumer", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Requires: []capability.Port{key.Port()}, New: func() plugin.Unit { return u }}))
		err := r.Run(t.Context())
		s := r.Snapshot()
		if !errors.Is(err, ErrBusy) || closed.Load() || len(s.Busy) != 2 || s.Resources["pool"] != Protected || s.Resources["consumer"] != Protected || s.Blockers[0].Phase != phase {
			t.Fatal(phase, err, s)
		}
	}
}

func TestLifecyclePendingStartupBusy(t *testing.T) {
	r := build(t, Options{AllowNoEntry: true, StartupTimeout: 20 * time.Millisecond}, unit("source", &testUnit{check: func(ctx context.Context) error {
		<-ctx.Done()
		time.Sleep(time.Millisecond)
		return ErrBusy
	}}))
	err := r.Run(t.Context())
	if !errors.Is(err, ErrBusy) || r.Snapshot().Resources["source"] != Protected {
		t.Fatal(err, r.Snapshot())
	}
}

// 保护资源时也要等待 Serve 的收尾错误，Run 与 Wait 必须得到同一结果。
func TestProtectedNodeJoinsTasks(t *testing.T) {
	flush := errors.New("flush failed")
	for _, atStop := range []bool{false, true} {
		entered := make(chan struct{})
		u := &testUnit{
			start: func(g plugin.Tasks) error {
				return g.Serve("listener", func(w plugin.Work) error {
					close(entered)
					<-w.Active.Done()
					time.Sleep(20 * time.Millisecond)
					return flush
				})
			},
			check: func(context.Context) error {
				<-entered
				if atStop {
					return errors.New("rollback")
				}
				return ErrBusy
			},
			close: func() error { t.Error("protected resource closed"); return nil },
		}
		var instance plugin.Unit = u
		if atStop {
			instance = &busyOnStop{u}
		}
		r := build(t, Options{ShutdownTimeout: time.Second}, workerUnit("job", instance))
		err := r.Run(t.Context())
		s := r.Snapshot()
		if !errors.Is(err, ErrBusy) || !errors.Is(err, flush) || !errors.Is(r.Wait(t.Context()), flush) || s.Tasks["job"] != 0 || s.Resources["job"] != Protected {
			t.Fatal(atStop, err, s)
		}
	}
}

type busyOnStop struct{ *testUnit }

func (*busyOnStop) Stop(context.Context) error { return ErrBusy }

type busyWorker struct{ *onlyStop }

func (*busyWorker) Start(_ context.Context, g plugin.Tasks) error {
	return g.Loop("job", func(plugin.Work) error { return ErrBusy })
}

func TestTaskBusyProtectsBeforeDrain(t *testing.T) {
	key := capability.Define[int]("pool")
	pool := &onlyStop{Resource: &plugin.Resource{Open: func(_ context.Context, s plugin.Scope) error { return plugin.Provide(s, key, 1) }}}
	job := &onlyStop{Resource: &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}}
	for _, u := range []*onlyStop{pool, job} {
		u.Release = func(context.Context) error { u.closed.Store(true); return nil }
	}
	r := build(t, Options{},
		plugin.Fixed("pool", plugin.Spec{Mode: plugin.ModeEnabled, Provides: []capability.Port{key.Port()}, New: func() plugin.Unit { return pool }}),
		plugin.Fixed("worker", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Requires: []capability.Port{key.Port()}, New: func() plugin.Unit { return &busyWorker{job} }}))
	err := r.Run(t.Context())
	s := r.Snapshot()
	if !errors.Is(err, ErrBusy) || !errors.Is(err, ErrTaskExited) || len(s.Blockers) != 2 || s.Tasks["worker"] != 0 {
		t.Fatal(err, s)
	}
	for id, u := range map[string]*onlyStop{"worker": job, "pool": pool} {
		if s.Resources[id] != Protected || u.drained.Load() || u.stopped.Load() || u.closed.Load() {
			t.Fatalf("unsafe cleanup of %s: %+v", id, s)
		}
	}
}
