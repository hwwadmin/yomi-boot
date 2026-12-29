package redisstream

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	yomiredis "github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func TestIdleReadReleasedBeforeRuntimeReturns(t *testing.T) {
	for _, block := range []int{50, 0, 5000} {
		t.Run(strconv.Itoa(block), func(t *testing.T) {
			addr, db, cleanup := redistest.NewServer(t)
			defer cleanup()
			client, err := yomiredis.NewClient(t.Context(), yomiredis.Config{Addr: addr, DB: db})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = client.Close() }()
			c, err := NewComponents(t.Context(), Config{BlockMS: block}, client)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			var calls atomic.Int32
			w := &streamWorker{Resource: &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}, manager: c.Consumer, handler: func(context.Context, Entry) HandleResult { calls.Add(1); return HandleAck }}
			b := app.New(app.Options{ShutdownTimeout: 600 * time.Millisecond})
			if err = b.Use(plugin.Fixed("reader", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return w }})); err != nil {
				t.Fatal(err)
			}
			r, err := b.Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			go func() { _ = r.Run(ctx) }()
			for {
				info, err := client.Info(ctx, "clients").Result()
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(info, "blocked_clients:1") {
					break
				}
				if ctx.Err() != nil {
					t.Fatal("read did not block")
				}
				time.Sleep(time.Millisecond * 2)
			}
			before := r.Snapshot()

			r.RequestStop(nil)
			err = r.Wait(ctx)
			after := r.Snapshot()

			_, perr := c.Publisher.AddBytes(ctx, "orders", []byte("after-return"))
			if perr != nil {
				t.Fatal(perr)
			}
			for r.Snapshot().Tasks["reader"] != 0 && ctx.Err() == nil {
				time.Sleep(time.Millisecond * 2)
			}
			pending, pe := client.XPending(ctx, "orders", "g").Result()
			if pe != nil {
				t.Fatal(pe)
			}
			if before.Inflight["reader"] != 0 || calls.Load() != 0 || err != nil || after.State != app.Stopped || after.Tasks["reader"] != 0 || pending.Count != 0 {
				t.Fatalf("block=%d calls=%d pending=%d after=%+v err=%v", block, calls.Load(), pending.Count, after, err)
			}
		})
	}
}

func TestManagedReadWindows(t *testing.T) {
	c := consumer{cfg: resolvedGroupConfig{block: 2 * time.Second}, work: &plugin.Work{MaxIntakeBlock: 150 * time.Millisecond}}
	if block, pause := c.readWindow(time.Hour); block != 150*time.Millisecond || pause != 0 {
		t.Fatal(block, pause)
	}
	if block, _ := c.readWindow(10 * time.Millisecond); block != 10*time.Millisecond {
		t.Fatal(block)
	}
	c.work.MaxIntakeBlock = 10 * time.Millisecond
	if block, pause := c.readWindow(time.Hour); block >= 0 || pause <= 0 {
		t.Fatal(block, pause)
	}
}
