package roundrobin

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/plugin"
)

type probeSchedule struct {
	*plugin.Resource
	locks  distlock.DistLockFactory
	name   string
	calls  atomic.Int32
	drains atomic.Int32
}

func (p *probeSchedule) Start(_ context.Context, g plugin.Tasks) error {
	return Managed(g)(Simple(p.name, time.Hour), func(context.Context) error { p.calls.Add(1); return nil }, p.locks)
}
func (p *probeSchedule) Drain(ctx context.Context) error { p.drains.Add(1); return nil }

type observedFactory struct {
	distlock.DistLockFactory
	miss chan struct{}
}

func (f observedFactory) GetLock(key string, opts ...distlock.LockOption) distlock.Lock {
	return watchedLock{f.DistLockFactory.GetLock(key, opts...), f.miss}
}

type (
	baseLock    = distlock.Lock
	watchedLock struct {
		baseLock
		miss chan struct{}
	}
)

func (l watchedLock) TryLock(ctx context.Context) (bool, error) {
	got, err := l.baseLock.TryLock(ctx)
	if !got && err == nil {
		close(l.miss)
	}
	return got, err
}

func TestContendedLockDoesNotHoldAdmission(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	factory, err := distlock.NewFactory(client)
	if err != nil {
		t.Fatal(err)
	}
	name := "probe-hourly-cleanup"
	held := factory.GetLock(frequencyLockKey(name), distlock.WithTTL(time.Minute), distlock.WithWatchdog(false))
	if got, err := held.TryLock(t.Context()); err != nil || !got {
		t.Fatal(got, err)
	}
	defer func() { _ = held.Unlock(t.Context()) }()
	miss := make(chan struct{})
	u := &probeSchedule{Resource: &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}, locks: observedFactory{factory, miss}, name: name}
	b := app.New(app.Options{ShutdownTimeout: 2 * time.Second})
	if err = b.Use(plugin.Fixed("sweeper", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return u }})); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	select {
	case <-miss:
	case <-ctx.Done():
		t.Fatal("lock miss did not occur", r.Snapshot())
	}

	before := r.Snapshot()

	r.RequestStop(nil)
	err = r.Wait(ctx)
	if err != nil || before.Inflight["sweeper"] != 0 || u.calls.Load() != 0 || u.drains.Load() != 1 || r.Snapshot().State != app.Stopped {
		t.Fatalf("waiting on lock counted as work, calls=%d drains=%d state=%+v err=%v", u.calls.Load(), u.drains.Load(), before, err)
	}
}

func TestLockAcquiredAfterGateClosedIsReleased(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	factory, err := distlock.NewFactory(client)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Simple("reject-on-stop", time.Second)
	w := plugin.Work{Intake: t.Context(), Active: t.Context(), Admit: func() (func(), bool) { return nil, false }}
	ran, err := tick(w, cfg, func(context.Context) error { t.Error("handler after shutdown"); return nil }, factory, nil)
	if ran || err != context.Canceled {
		t.Fatal(ran, err)
	}
	for _, key := range []string{execLockKey(cfg.Name), frequencyLockKey(cfg.Name)} {
		lock := factory.GetLock(key)
		if got, err := lock.TryLock(t.Context()); !got || err != nil {
			t.Fatal(got, err)
		}
		if err := lock.Unlock(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}
