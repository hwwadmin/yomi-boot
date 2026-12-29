package main

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"

	redisv9 "github.com/redis/go-redis/v9"
)

func TestStreamWorkerAcknowledgesBeforeClose(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	t.Setenv("YOMI_REDIS_ADDR", client.Options().Addr)
	t.Setenv("YOMI_REDIS_DB", strconv.Itoa(client.Options().DB))
	id, err := client.XAdd(t.Context(), &redisv9.XAddArgs{Stream: "demo:orders", Values: map[string]any{"payload": "order"}}).Result()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var processed []string
	r, err := build(ctx, "config.yml", func(_ context.Context, entry redisstream.Entry) redisstream.HandleResult {
		processed = append(processed, entry.ID)
		cancel()
		return redisstream.HandleAck
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Plan().CloseOrder, []string{"orders", "redisstream-consumer", "redis"}) {
		t.Fatal(r.Plan())
	}
	if err = r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	pending, err := client.XPending(t.Context(), "demo:orders", "order-workers").Result()
	if err != nil || pending.Count != 0 || !slices.Equal(processed, []string{id}) {
		t.Fatalf("processed=%v pending=%v err=%v", processed, pending, err)
	}
}
