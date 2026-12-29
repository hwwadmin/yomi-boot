package redisstream

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/plugin"

	redisv9 "github.com/redis/go-redis/v9"
)

func TestManagedSubscriptionRequiresContextTimeout(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	manager, err := NewSubscriptions(Config{}, client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Close() }()
	err = manager.Subscribe(t.Context(), nil, "orders", GroupConfig{Stream: "orders", Group: "g", Consumer: "worker"}, func(context.Context, Entry) HandleResult { return HandleAck })
	if err == nil || !strings.Contains(err.Error(), "ContextTimeoutEnabled") {
		t.Fatal(err)
	}
	if n, err := client.Exists(t.Context(), "orders").Result(); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestManagedPauseRechecksPending(t *testing.T) {
	for _, mode := range []string{"retained", "transferred", "same-name", "fast-recovery"} {
		t.Run(mode, func(t *testing.T) {
			client := managedClient(t)
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			add := func() string {
				id, err := client.XAdd(ctx, &redisv9.XAddArgs{Stream: "orders", Values: map[string]any{"v": "payload"}}).Result()
				if err != nil {
					t.Fatal(err)
				}
				return id
			}
			first, second := add(), add()
			manager, err := NewSubscriptions(Config{Count: 2, BlockMS: 50}, client)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = manager.Close() }()
			var offline atomic.Bool
			open := func(context.Context, plugin.Scope) error { return nil }
			dep := &plugin.MonitoredResource{Resource: plugin.Resource{Open: open}, Probe: func(context.Context) error {
				if offline.Load() {
					return errors.New("offline")
				}
				return nil
			}}
			var r *app.Runtime
			var calls []string
			reader := &streamWorker{Resource: &plugin.Resource{Open: open}, manager: manager, handler: func(_ context.Context, entry Entry) HandleResult {
				calls = append(calls, entry.ID)
				if entry.ID == first {
					offline.Store(true)
					if mode == "fast-recovery" {
						for (offline.Load() || !r.Snapshot().Admitting) && ctx.Err() == nil {
							time.Sleep(time.Millisecond)
						}
					} else {
						for r.Snapshot().Admitting && ctx.Err() == nil {
							time.Sleep(time.Millisecond)
						}
					}
				} else if entry.ID != second {
					r.RequestStop(nil)
				}
				return HandleAck
			}}
			b := app.New(app.Options{HealthPolicies: map[string]app.HealthPolicy{"dep": app.Critical}, HealthInterval: 5 * time.Millisecond, PauseOnCriticalFailure: true})
			if err = b.Use(plugin.Fixed("dep", plugin.Spec{Enabled: true, New: func() plugin.Unit { return dep }}), plugin.Fixed("reader", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return reader }})); err != nil {
				t.Fatal(err)
			}
			r, err = b.Build(ctx)
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = r.Run(ctx) }()
			defer func() { r.RequestStop(nil); _ = r.Wait(t.Context()) }()
			for {
				if ctx.Err() != nil {
					t.Fatal(ctx.Err(), r.Snapshot())
				}
				s := r.Snapshot()
				if s.Degraded && mode == "fast-recovery" {
					break
				}
				if s.Degraded && s.Inflight["reader"] == 0 {
					p, err := client.XPending(ctx, "orders", "g").Result()
					if err != nil || p.Count != 1 || p.Lower != second {
						t.Fatalf("prefix not acknowledged: %v %v", p, err)
					}
					break
				}
				time.Sleep(time.Millisecond)
			}
			claim := func(name string) {
				got, err := client.XClaim(ctx, &redisv9.XClaimArgs{Stream: "orders", Group: "g", Consumer: name, Messages: []string{second}}).Result()
				if err != nil || len(got) != 1 || got[0].ID != second {
					t.Fatal(got, err)
				}
			}
			if mode != "retained" {
				claim("next")
				if mode == "same-name" {
					claim("worker")
				} else if n, err := client.XAck(ctx, "orders", "g", second).Result(); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
			last := add()
			offline.Store(false)
			if err = r.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			want := []string{first, last}
			if mode == "retained" {
				want = []string{first, second, last}
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("calls=%v want=%v", calls, want)
			}
			p, err := client.XPending(ctx, "orders", "g").Result()
			if err != nil || (mode == "same-name" && (p.Count != 1 || p.Lower != second)) || (mode != "same-name" && p.Count != 0) {
				t.Fatal(p, err)
			}
		})
	}
}
