package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/task"
)

func TestInterruptedStartSealsTasksBeforeRollback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resume := make(chan struct{})
		late := make(chan error, 1)
		job := &testResource{name: "slow", hooks: Hooks{Entry: true, Start: func(ctx context.Context, g task.Group) error {
			<-ctx.Done()
			<-resume
			late <- g.Loop("late", func(task.Work) error { return nil })
			return nil
		}}}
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
		if s.Tasks["slow"] != 0 || s.Resources["slow"] != Released {
			t.Fatal(s)
		}
	})
}

type onlyStop struct {
	drained, stopped, closed atomic.Bool
}

func (u *onlyStop) hooks() Hooks {
	return Hooks{
		Drain: func(context.Context) error { u.drained.Store(true); return nil },
		Stop:  func(context.Context) error { u.stopped.Store(true); return ErrBusy },
		Close: func(context.Context) error { u.closed.Store(true); return nil },
	}
}

func TestLifecycleStopper(t *testing.T) {
	for _, starter := range []bool{false, true} {
		var r *Runtime
		u := &onlyStop{}
		obj := u.hooks()
		if starter {
			obj.Start = func(context.Context, task.Group) error { return nil }
		}
		r = build(t, Options{}, unit("pool", obj), workerUnit("worker", Hooks{Start: func(_ context.Context, g task.Group) error {
			return g.Loop("job", func(w task.Work) error { r.RequestStop(nil); return nil })
		}}))
		err := r.Run(t.Context())
		if !u.drained.Load() || !u.stopped.Load() || u.closed.Load() || !errors.Is(err, ErrBusy) || r.Snapshot().Resources["pool"] != Protected {
			t.Fatal(starter, err, r.Snapshot())
		}
	}
}

func TestLifecycleStartupBusy(t *testing.T) {
	for _, phase := range []string{"start", "task"} {
		var closed atomic.Bool
		pool := resourceUnit("pool", func() error { closed.Store(true); return nil })
		u := Hooks{}
		switch phase {
		case "start":
			u.Start = func(context.Context, task.Group) error { return ErrBusy }
		case "task":
			u.Start = func(_ context.Context, g task.Group) error {
				return g.Loop("read", func(task.Work) error { return ErrBusy })
			}
		}
		worker := workerUnit("consumer", u)
		r := build(t, Options{}, pool, worker)
		err := r.Run(t.Context())
		s := r.Snapshot()
		if !errors.Is(err, ErrBusy) || closed.Load() || s.Resources["pool"] != Protected || s.Resources["consumer"] != Protected || s.Blockers[0].Phase != phase {
			t.Fatal(phase, err, s)
		}
	}
}

func TestLifecyclePendingStartupBusy(t *testing.T) {
	r := build(t, Options{StartupTimeout: 20 * time.Millisecond}, workerUnit("source", Hooks{Start: func(ctx context.Context, _ task.Group) error {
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
func TestProtectionStillWaitsForTasks(t *testing.T) {
	flush := errors.New("flush failed")
	for _, atStop := range []bool{false, true} {
		entered := make(chan struct{})
		u := Hooks{
			Start: func(_ context.Context, g task.Group) error {
				if err := g.Serve("listener", func(w task.Work) error {
					close(entered)
					<-w.Active.Done()
					time.Sleep(20 * time.Millisecond)
					return flush
				}); err != nil {
					return err
				}
				<-entered
				if atStop {
					return errors.New("rollback")
				}
				return ErrBusy
			},
			Close: func(context.Context) error { t.Error("protected resource closed"); return nil },
		}
		if atStop {
			u.Stop = func(context.Context) error { return ErrBusy }
		}
		r := build(t, Options{ShutdownTimeout: time.Second}, workerUnit("job", u))
		err := r.Run(t.Context())
		s := r.Snapshot()
		if !errors.Is(err, ErrBusy) || !errors.Is(err, flush) || !errors.Is(r.Wait(t.Context()), flush) || s.Tasks["job"] != 0 || s.Resources["job"] != Protected {
			t.Fatal(atStop, err, s)
		}
	}
}

func TestTaskBusyProtectsBeforeDrain(t *testing.T) {
	pool := &onlyStop{}
	job := &onlyStop{}
	db := unit("pool", pool.hooks())
	worker := workerUnit("worker", job.hooks())
	worker.hooks.Start = func(_ context.Context, g task.Group) error {
		return g.Loop("job", func(task.Work) error { return ErrBusy })
	}
	r := build(t, Options{}, db, worker)
	err := r.Run(t.Context())
	s := r.Snapshot()
	if !errors.Is(err, ErrBusy) || !errors.Is(err, ErrTaskExited) || len(s.Blockers) != 1 || s.Blockers[0].Resource != "worker" || s.Tasks["worker"] != 0 {
		t.Fatal(err, s)
	}
	for id, u := range map[string]*onlyStop{"worker": job, "pool": pool} {
		if s.Resources[id] != Protected || u.drained.Load() || u.stopped.Load() || u.closed.Load() {
			t.Fatalf("unsafe cleanup of %s: %+v", id, s)
		}
	}
}
