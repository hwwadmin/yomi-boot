package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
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
		if h, ok := s.Health["storage"]; ok && h.Healthy == healthy {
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
	r := build(t, Options{HealthInterval: 5 * time.Millisecond}, unit("storage", u))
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
	r := build(t, Options{HealthInterval: time.Millisecond, HealthTimeout: 10 * time.Millisecond, ShutdownTimeout: 240 * time.Millisecond}, unit("storage", u))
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
