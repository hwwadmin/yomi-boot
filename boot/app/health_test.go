package app

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/plugin"
)

type healthUnit struct {
	*testUnit
	probe func(context.Context) error
}

func (u healthUnit) Health(ctx context.Context) error { return u.probe(ctx) }

func newHealthUnit(probe func(context.Context) error) healthUnit {
	return healthUnit{testUnit: &testUnit{start: func(g plugin.Tasks) error {
		return g.Loop("listen", func(w plugin.Work) error { <-w.Intake.Done(); return w.Intake.Err() })
	}}, probe: probe}
}

func awaitHealth(t *testing.T, r *Runtime, healthy bool) Snapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s := r.Snapshot()
		if h, ok := s.Health["storage"]; ok && s.State == Running && h.Healthy == healthy {
			return s
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("health did not converge: %+v", r.Snapshot())
	return Snapshot{}
}

func TestHealthDegradesAndRecovers(t *testing.T) {
	var recovered atomic.Bool
	cause := errors.New("offline")
	u := newHealthUnit(func(context.Context) error {
		if recovered.Load() {
			return nil
		}
		return cause
	})
	r := build(t, Options{HealthInterval: 5 * time.Millisecond}, workerUnit("storage", u))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	unhealthy := awaitHealth(t, r, false)
	if unhealthy.Ready || !unhealthy.Degraded || unhealthy.State != Running || !errors.Is(unhealthy.Health["storage"].Err, cause) {
		t.Fatal(unhealthy)
	}
	recovered.Store(true)
	healthy := awaitHealth(t, r, true)
	if !healthy.Ready || healthy.Degraded || healthy.Health["storage"].Err != nil {
		t.Fatal(healthy)
	}
	r.RequestStop(nil)
	if err := r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestStuckHealthCheckProtectsResource(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	var closed atomic.Bool
	u := newHealthUnit(func(context.Context) error { calls.Add(1); <-release; return nil })
	u.close = func() error { closed.Store(true); return nil }
	r := build(t, Options{HealthInterval: time.Millisecond, HealthTimeout: 10 * time.Millisecond, ShutdownTimeout: 240 * time.Millisecond}, workerUnit("storage", u))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	if s := awaitHealth(t, r, false); s.Health["storage"].ErrorCode != "TIMEOUT" {
		t.Fatal(s.Health)
	}
	r.RequestStop(nil)
	if err := r.Wait(ctx); !errors.Is(err, ErrBusy) || calls.Load() != 1 || closed.Load() {
		t.Fatal(err, calls.Load(), closed.Load())
	}
	if blockers := r.Snapshot().Blockers; len(blockers) != 1 || blockers[0].Phase != "stop.health" {
		t.Fatal(blockers)
	}
}

func TestFirstProbeBeforeAdmission(t *testing.T) {
	for _, policy := range []HealthPolicy{Critical, Degradable, Informational} {
		t.Run(string(policy), func(t *testing.T) {
			var calls atomic.Int32
			entered, release := make(chan struct{}), make(chan struct{})
			cause := errors.New("offline")
			u := newHealthUnit(func(ctx context.Context) error {
				close(entered)
				select {
				case <-release:
					return cause
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			u.start = func(g plugin.Tasks) error {
				return g.Loop("job", func(w plugin.Work) error { calls.Add(1); <-w.Intake.Done(); return nil })
			}
			r := build(t, Options{HealthPolicies: map[string]HealthPolicy{"storage": policy}}, workerUnit("storage", u))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			go func() { _ = r.Run(ctx) }()
			wait(t, entered)
			if s := r.Snapshot(); s.State != Checking || s.Ready || s.Admitting || calls.Load() != 0 {
				t.Fatal(s)
			}
			close(release)
			if policy == Critical {
				if err := r.Wait(ctx); !errors.Is(err, cause) || calls.Load() != 0 || r.Snapshot().Resources["storage"] != Released {
					t.Fatal(err, r.Snapshot())
				}
				return
			}
			s := awaitHealth(t, r, false)
			if s.Ready != (policy == Informational) || s.Degraded != (policy == Degradable) || !s.Admitting {
				t.Fatal(s)
			}
			r.RequestStop(nil)
			if err := r.Wait(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCriticalPauseAndResume(t *testing.T) {
	var down atomic.Bool
	u := newHealthUnit(func(context.Context) error {
		if down.Load() {
			return errors.New("offline")
		}
		return nil
	})
	ch := make(chan plugin.Work, 1)
	u.start = func(g plugin.Tasks) error {
		return g.Loop("reader", func(w plugin.Work) error { ch <- w; <-w.Intake.Done(); return w.Intake.Err() })
	}
	r := build(t, Options{HealthInterval: 5 * time.Millisecond, PauseOnCriticalFailure: true, HealthPolicies: map[string]HealthPolicy{"storage": Critical}}, workerUnit("storage", u))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	var w plugin.Work
	select {
	case w = <-ch:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	down.Store(true)
	s := awaitHealth(t, r, false)
	if _, ok := w.Admit(); ok || s.Admitting || s.Ready || !s.Degraded || s.Health["storage"].LastHealthyAt.IsZero() {
		t.Fatal(s)
	}
	resumed := make(chan struct{})
	go func() {
		if done, ok := w.AwaitAdmission(); ok {
			done()
			close(resumed)
		}
	}()
	down.Store(false)
	wait(t, resumed)
	h := awaitHealth(t, r, true)
	if !h.Ready || !h.Admitting || !h.Health["storage"].ChangedAt.After(s.Health["storage"].ChangedAt) {
		t.Fatal(h)
	}
	down.Store(true)
	awaitHealth(t, r, false)
	r.RequestStop(nil)
	if err := w.WaitForIntake(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestHealthPolicyRequiresActiveTarget(t *testing.T) {
	b := New(Options{HealthPolicies: map[string]HealthPolicy{"storage": Critical}})
	if err := b.Use(plugin.Fixed("storage", plugin.Disabled("disabled"))); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Build(t.Context()); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}

func TestLateHealthBusyPreventsRelease(t *testing.T) {
	var closed atomic.Bool
	u := newHealthUnit(func(ctx context.Context) error {
		<-ctx.Done()
		time.Sleep(time.Millisecond)
		return ErrBusy
	})
	u.close = func() error { closed.Store(true); return nil }
	r := build(t, Options{HealthPolicies: map[string]HealthPolicy{"storage": Informational}, HealthTimeout: 10 * time.Millisecond}, workerUnit("storage", u))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := r.Run(ctx); !errors.Is(err, ErrBusy) || closed.Load() || r.Snapshot().Resources["storage"] != Protected {
		t.Fatal(err, r.Snapshot())
	}
}

func TestAdmissionNeedsAllCriticalProbes(t *testing.T) {
	var a, b atomic.Bool
	probe := func(down *atomic.Bool) healthUnit {
		return newHealthUnit(func(context.Context) error {
			if down.Load() {
				return errors.New("offline")
			}
			return nil
		})
	}
	r := build(t, Options{HealthInterval: 5 * time.Millisecond, PauseOnCriticalFailure: true, HealthPolicies: map[string]HealthPolicy{"storage": Critical, "cache": Critical}}, workerUnit("storage", probe(&a)), workerUnit("cache", probe(&b)))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	waitHealth := func(storage, cache bool) Snapshot {
		t.Helper()
		for ctx.Err() == nil {
			s := r.Snapshot()
			if s.State == Running && s.Health["storage"].Healthy == storage && s.Health["cache"].Healthy == cache {
				return s
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal(ctx.Err(), r.Snapshot())
		return Snapshot{}
	}
	waitHealth(true, true)
	a.Store(true)
	b.Store(true)
	waitHealth(false, false)
	a.Store(false)
	if s := waitHealth(true, false); s.Admitting || s.Ready {
		t.Fatal(s)
	}
	b.Store(false)
	if s := waitHealth(true, true); !s.Admitting || !s.Ready {
		t.Fatal(s)
	}
	r.RequestStop(nil)
	if err := r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

// 显式策略无法满足时，工厂可以构造对象，但该节点不能获取资源。
func TestHealthContractBeforeInit(t *testing.T) {
	u := &testUnit{
		init:  func() error { t.Error("unexpected Init"); return nil },
		start: func(plugin.Tasks) error { t.Error("unexpected Start"); return nil },
		close: func() error { t.Error("unexpected Close"); return nil },
	}
	r := build(t, Options{HealthPolicies: map[string]HealthPolicy{"storage": Critical}}, workerUnit("storage", u))
	if err := r.Run(t.Context()); !errors.Is(err, ErrContract) || r.Snapshot().Resources["storage"] != NotAcquired {
		t.Fatal(err, r.Snapshot())
	}
}

func TestStartupDegradationRetriesUntilRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		u := newHealthUnit(func(context.Context) error {
			if calls.Add(1) < 3 {
				return errors.New("offline")
			}
			return nil
		})
		r := build(t, Options{HealthPolicies: map[string]HealthPolicy{"storage": Degradable}}, workerUnit("storage", u))
		go func() { _ = r.Run(t.Context()) }()
		synctest.Wait()
		if s := r.Snapshot(); s.Ready || !s.Admitting || !s.Degraded || calls.Load() != 1 {
			t.Fatal(s)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if s := r.Snapshot(); !s.Ready || !s.Admitting || s.Degraded || calls.Load() != 3 {
			t.Fatal(s, calls.Load())
		}
		r.RequestStop(nil)
		if err := r.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestConcurrentShutdownBlockers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		var r *Runtime
		calls := 0
		u := newHealthUnit(func(context.Context) error {
			calls++
			if calls > 1 {
				close(started)
				<-release
			}
			return nil
		})
		u.start = func(g plugin.Tasks) error {
			return g.Loop("slow", func(w plugin.Work) error {
				done, ok := w.Admit()
				if !ok {
					return errors.New("not admitted")
				}
				defer done()
				<-started
				r.RequestStop(nil)
				<-release
				return nil
			})
		}
		r = build(t, Options{HealthInterval: time.Second, HealthTimeout: time.Second, ShutdownTimeout: 4 * time.Second}, workerUnit("storage", u))
		err := r.Run(t.Context())
		s := r.Snapshot()
		close(release)
		synctest.Wait()
		if !errors.Is(err, ErrBusy) || s.Tasks["storage"] != 1 || s.Inflight["storage"] != 1 || !s.Health["storage"].ProbeUnfinished || s.Resources["storage"] != Protected || s.Shutdown.Elapsed > 4*time.Second {
			t.Fatalf("err=%v snapshot=%+v", err, s)
		}
		var phases []string
		for _, b := range s.Blockers {
			phases = append(phases, b.Phase)
		}
		if !slices.Equal(phases, []string{"stop.health", "stop.tasks", "stop.idle"}) {
			t.Fatalf("blockers: %v", phases)
		}
		for _, phase := range phases {
			if !slices.ContainsFunc(s.History, func(h PhaseResult) bool { return h.Phase == phase && h.Outcome == WaitTimeout }) {
				t.Fatalf("missing %s history", phase)
			}
		}
	})
}
