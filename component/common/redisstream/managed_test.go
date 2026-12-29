package redisstream

import (
	"context"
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

func TestManagedStopMidBatch(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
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
	if err = b.Use(plugin.Fixed("worker", plugin.Spec{Enabled: true, New: func() plugin.Unit { return worker }})); err != nil {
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
