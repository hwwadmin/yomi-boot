package redisstream

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	yomiredis "github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/plugin"

	"github.com/redis/go-redis/v9"
)

type delayedStreamRead struct {
	client *redis.Client
	delay  time.Duration
	called chan error
	once   sync.Once
}

func (p *delayedStreamRead) DialHook(next redis.DialHook) redis.DialHook { return next }

func (p *delayedStreamRead) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (p *delayedStreamRead) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "xreadgroup" {
			p.once.Do(func() {
				var err error
				if p.delay > 0 {
					err = p.client.Do(ctx, "CLIENT", "PAUSE", p.delay.Milliseconds(), "ALL").Err()
				}
				p.called <- err
			})
		}
		return next(ctx, cmd)
	}
}

func TestManagedReadDeadline(t *testing.T) {
	const delay = time.Second
	addr, db, release := redistest.NewServer(t)
	defer release()
	closeResource := func(resource io.Closer) {
		if err := resource.Close(); err != nil {
			t.Error(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	ctrl, err := yomiredis.NewClient(ctx, yomiredis.Config{Addr: addr, DB: db})
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(ctrl)
	client, err := yomiredis.NewClient(ctx, yomiredis.Config{Addr: addr, DB: db, CommandTimeoutMs: 250})
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(client)
	p := &delayedStreamRead{client: ctrl, delay: delay, called: make(chan error, 1)}
	client.AddHook(p)
	manager, err := NewSubscriptions(Config{}, client)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(manager)
	var calls atomic.Int32
	w := &streamWorker{
		Resource: &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }},
		manager:  manager,
		handler:  func(context.Context, Entry) HandleResult { calls.Add(1); return HandleAck },
	}
	b := app.New(app.Options{ShutdownTimeout: 600 * time.Millisecond})
	if err = b.Use(plugin.Fixed("reader", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return w }})); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = r.Run(ctx) }()
	select {
	case e := <-p.called:
		if e != nil {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	time.Sleep(30 * time.Millisecond)
	now := time.Now()
	r.RequestStop(nil)
	err = r.Wait(ctx)
	spent := time.Since(now)
	s := r.Snapshot()
	id, e := ctrl.XAdd(ctx, &redis.XAddArgs{Stream: "orders", Values: map[string]any{"key": "after-stop"}}).Result()
	if e != nil {
		t.Fatal(e)
	}
	pending, e := ctrl.XPending(ctx, "orders", "g").Result()
	if e != nil {
		t.Fatal(e)
	}
	if err != nil || spent > 600*time.Millisecond || s.State != app.Stopped || s.Tasks["reader"] != 0 || pending.Count != 0 || calls.Load() != 0 {
		t.Fatalf("delayed read: shutdown=%v error=%v state=%+v pending=%d calls=%d", spent, err, s, pending.Count, calls.Load())
	}
	records, e := ctrl.XReadGroup(ctx, &redis.XReadGroupArgs{Streams: []string{"orders", ">"}, Group: "g", Consumer: "next", Count: 1, Block: -1}).Result()
	if e != nil || len(records) != 1 || len(records[0].Messages) != 1 || records[0].Messages[0].ID != id {
		t.Fatalf("next worker: %v %v", records, e)
	}
}
