package redisstream

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/plugin"

	redisv9 "github.com/redis/go-redis/v9"
)

type streamWorker struct {
	*plugin.Resource
	manager Subscriptions
	handler Handler
}

func (w *streamWorker) Start(ctx context.Context, tasks plugin.Tasks) error {
	return w.manager.Subscribe(ctx, tasks, "consume", GroupConfig{Stream: "orders", Group: "g", Consumer: "worker", Start: "0"}, w.handler)
}

func managedClient(t *testing.T) *redisv9.Client {
	t.Helper()
	addr, db, _ := redistest.NewServer(t)
	client := redisv9.NewClient(&redisv9.Options{Addr: addr, DB: db, ContextTimeoutEnabled: true})
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}

func TestManagedStopMidBatch(t *testing.T) {
	client := managedClient(t)
	zero := int64(0)
	components, err := NewComponents(t.Context(), Config{DefaultMaxLen: &zero, Count: 5, BlockMS: 100}, client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := components.Close(); err != nil {
			t.Error(err)
		}
	}()
	ids := make([]string, 5)
	for i := range ids {
		ids[i], err = components.Publisher.AddBytes(t.Context(), "orders", []byte("payload"))
		if err != nil {
			t.Fatal(err)
		}
	}
	var calls int
	var runtime *app.Runtime
	worker := &streamWorker{
		Resource: &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }},
		manager:  components.Consumer,
		handler: func(ctx context.Context, entry Entry) HandleResult {
			calls++
			runtime.RequestStop(nil)
			if ctx.Err() != nil || entry.ID != ids[0] {
				t.Errorf("unexpected message or cancellation: %s %v", entry.ID, ctx.Err())
			}
			return HandleAck
		},
	}
	b := app.New(app.Options{})
	if err = b.Use(plugin.Fixed("worker", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return worker }})); err != nil {
		t.Fatal(err)
	}
	runtime, err = b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err = runtime.Run(ctx); err != nil {
		t.Fatal(err)
	}
	pending, err := client.XPendingExt(t.Context(), &redisv9.XPendingExtArgs{Stream: "orders", Group: "g", Start: "-", End: "+", Count: 5}).Result()
	if err != nil || calls != 1 || len(pending) != 4 {
		t.Fatalf("handler calls=%d pending=%v err=%v", calls, pending, err)
	}
	for i, item := range pending {
		if item.ID != ids[i+1] {
			t.Fatalf("unexpected pending ID %s", item.ID)
		}
	}
}

func TestDuplicateSubscriptionFailsBeforeDelivery(t *testing.T) {
	client := managedClient(t)
	c, err := NewComponents(t.Context(), Config{BlockMS: 50}, client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	id, err := c.Publisher.AddBytes(t.Context(), "orders", []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	for _, names := range [][]string{{"alpha", "beta"}, {"retry"}} {
		var runtime *app.Runtime
		b := app.New(app.Options{})
		for _, name := range names {
			w := &streamWorker{Resource: &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}, manager: c.Consumer, handler: func(_ context.Context, e Entry) HandleResult {
				if e.ID != id {
					t.Errorf("got %s", e.ID)
				}
				calls.Add(1)
				runtime.RequestStop(nil)
				return HandleAck
			}}
			if err = b.Use(plugin.Fixed(name, plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return w }})); err != nil {
				t.Fatal(err)
			}
		}
		runtime, err = b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		err = runtime.Run(ctx)
		cancel()
		if len(names) > 1 {
			if !errors.Is(err, app.ErrPhase) || !strings.Contains(err.Error(), "已存在") || calls.Load() != 0 {
				t.Fatalf("premature delivery: calls=%d err=%v", calls.Load(), err)
			}
		} else if err != nil || calls.Load() != 1 {
			t.Fatalf("reservation not released or message lost: %v %d", err, calls.Load())
		}
	}
}
