package app

import (
	"context"
	"errors"
	"github.com/hwwadmin/yomi-boot/plugin"
	"sync/atomic"
	"testing"
	"time"
)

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
		r = build(t, Options{}, unit("pool", obj), unit("worker", &testUnit{start: func(g plugin.Tasks) error {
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
		key := plugin.Define[int]("pool")
		pool := plugin.Fixed("pool", plugin.Value(key, nil, func(context.Context, plugin.Scope) (int, error) { return 1, nil }, func(context.Context, int) error { closed.Store(true); return nil }))
		u := &testUnit{}
		switch phase {
		case "init":
			u.init = func() error { return ErrBusy }
		case "start":
			u.start = func(plugin.Tasks) error { return ErrBusy }
		case "check":
			u.check = func(context.Context) error { return ErrBusy }
		case "task":
			u.start = func(g plugin.Tasks) error { return g.Loop("read", func(plugin.Work) error { return ErrBusy }) }
		}
		r := build(t, Options{}, pool, plugin.Fixed("consumer", plugin.Spec{Enabled: true, Requires: []plugin.Port{key.Port()}, New: func() plugin.Unit { return u }}))
		err := r.Run(t.Context())
		s := r.Snapshot()
		if !errors.Is(err, ErrBusy) || closed.Load() || len(s.Busy) != 2 || s.Resources["pool"] != Protected || s.Resources["consumer"] != Protected || s.Blockers[0].Phase != phase {
			t.Fatal(phase, err, s)
		}
	}
}

func TestLifecyclePendingStartupBusy(t *testing.T) {
	r := build(t, Options{StartupTimeout: 20 * time.Millisecond}, unit("source", &testUnit{check: func(ctx context.Context) error {
		<-ctx.Done()
		time.Sleep(time.Millisecond)
		return ErrBusy
	}}))
	err := r.Run(t.Context())
	if !errors.Is(err, ErrBusy) || r.Snapshot().Resources["source"] != Protected {
		t.Fatal(err, r.Snapshot())
	}
}
