// Package redisstream 消费单测
//
// @author zwei
package redisstream

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/internal/telemetry"

	redisv9 "github.com/redis/go-redis/v9"
)

func TestDefaultPublisherRetainsUnreadAndPendingAcrossBacklog(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	ctx := context.Background()
	rt := toRuntimeConfig(Config{})
	const stream = "backlog"
	for _, group := range []string{"pending", "unread"} {
		if err := client.XGroupCreateMkStream(ctx, stream, group, "0").Err(); err != nil {
			t.Fatal(err)
		}
	}
	pub := NewPublisher(client, rt)
	first, err := pub.AddBytes(ctx, stream, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	read := func(group string) redisv9.XMessage {
		t.Helper()
		batch, err := client.XReadGroup(ctx, &redisv9.XReadGroupArgs{
			Group: group, Consumer: "one", Streams: []string{stream, ">"}, Count: 1, Block: time.Second,
		}).Result()
		if err != nil {
			t.Fatal(err)
		}
		return batch[0].Messages[0]
	}
	if msg := read("pending"); msg.ID != first {
		t.Fatalf("首条=%s", msg.ID)
	}
	// 管线快速堆积超过旧默认 10 万条，再由真实发布器触发一次 XADD。
	for range 101 {
		pipe := client.Pipeline()
		for range 1000 {
			pipe.XAdd(ctx, &redisv9.XAddArgs{Stream: stream, Values: []string{"payload", "next"}})
		}
		if _, err := pipe.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pub.AddBytes(ctx, stream, []byte("last")); err != nil {
		t.Fatal(err)
	}
	if msg := read("unread"); msg.ID != first {
		t.Errorf("未读消息被裁剪: got=%s want=%s", msg.ID, first)
	}
	cfg, err := NewConsumerManager(client, rt).resolveGroupConfig(GroupConfig{Stream: stream, Group: "pending", Consumer: "two", ClaimMinIdle: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	c := &consumer{client: client, runtime: rt, cfg: cfg}
	var replayed string
	c.claimPending(ctx, func(_ context.Context, entry Entry) HandleResult {
		replayed = entry.ID
		return HandleAck
	})
	if replayed != first {
		t.Fatalf("待确认的消息未重投: got=%s want=%s", replayed, first)
	}
}

func TestConsumerRecreatesMissingGroupWithoutSkippingGap(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	components, err := NewComponents(t.Context(), Config{BlockMS: 50, ClaimIntervalMS: 100}, client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = components.Close() }()
	const stream = "recreate"
	got := make(chan string, 4)
	err = components.Consumer.Start(ctx, "record", GroupConfig{Stream: stream, Group: "g", Consumer: "worker", Start: "$"}, func(_ context.Context, e Entry) HandleResult {
		got <- string(e.Payload())
		return HandleAck
	})
	if err != nil {
		t.Fatal(err)
	}
	expect := func(want string) {
		t.Helper()
		select {
		case value := <-got:
			if value != want {
				t.Fatalf("got %q want %q", value, want)
			}
		case <-ctx.Done():
			t.Fatalf("等待 %q 超时", want)
		}
	}
	if _, err := components.Publisher.AddBytes(ctx, stream, []byte("before")); err != nil {
		t.Fatal(err)
	}
	expect("before")
	for {
		pending, err := client.XPending(ctx, stream, "g").Result()
		if err != nil {
			t.Fatal(err)
		}
		if pending.Count == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// 在同一 Redis 事务中重建流并写入消息，确保消费组恢复前已经有新消息。
	if _, err := client.TxPipelined(ctx, func(pipe redisv9.Pipeliner) error {
		pipe.Del(ctx, stream)
		pipe.XAdd(ctx, &redisv9.XAddArgs{Stream: stream, Values: map[string]any{PayloadField: "during"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	expect("during")
	if _, err := components.Publisher.AddBytes(ctx, stream, []byte("after")); err != nil {
		t.Fatal(err)
	}
	expect("after")
}

func TestConsumerDoesNotClaimItsActiveBatch(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	components, err := NewComponents(t.Context(), Config{BlockMS: 50, Count: 2, ClaimMinIdleMS: 80, ClaimIntervalMS: 30}, client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = components.Close() }()
	const stream = "active-batch"
	for _, s := range []string{"dead", "slow"} {
		if _, err := components.Publisher.AddBytes(ctx, stream, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	slow := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	err = components.Consumer.Start(ctx, "one", GroupConfig{Stream: stream, Group: "g", Consumer: "one", Start: "0"}, func(ctx context.Context, e Entry) HandleResult {
		calls.Add(1)
		if string(e.Payload()) == "dead" {
			return HandleDead
		}
		slow <- struct{}{}
		select {
		case <-ctx.Done():
			return HandleRetry
		case <-release:
			return HandleAck
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-slow:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// 跨过认领空闲阈值和多个认领间隔，首条写入死信时已确认，仅慢消息仍待确认。
	time.Sleep(250 * time.Millisecond)
	pending, err := client.XPendingExt(ctx, &redisv9.XPendingExtArgs{Stream: stream, Group: "g", Start: "-", End: "+", Count: 2}).Result()
	close(release)
	if err != nil || len(pending) != 1 || pending[0].RetryCount != 1 {
		t.Fatalf("不应重新认领本批消息: %+v err=%v", pending, err)
	}
	for {
		pel, err := client.XPending(ctx, stream, "g").Result()
		if err != nil {
			t.Fatal(err)
		}
		if pel.Count == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := components.Consumer.Stop("one"); err != nil {
		t.Fatal(err)
	}
	if n, err := client.XLen(ctx, stream+"_dead").Result(); err != nil || n != 1 || calls.Load() != 2 {
		t.Fatalf("调用=%d 死信=%d err=%v", calls.Load(), n, err)
	}
}

func TestConsumer_AckFlow(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	zero := int64(0)
	cfg := Config{
		DefaultMaxLen:   &zero,
		BlockMS:         200,
		Count:           10,
		ClaimMinIdleMS:  1000,
		ClaimIntervalMS: 500,
	}
	components, err := NewComponents(t.Context(), cfg, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var got atomic.Int32
	done := make(chan struct{})
	err = components.Consumer.Start(ctx, "c1", GroupConfig{
		Stream:   "demo",
		Group:    "g1",
		Consumer: "worker-1",
		Start:    "0",
	}, func(_ context.Context, entry Entry) HandleResult {
		if string(entry.Payload()) != "hello" {
			t.Errorf("payload=%q", entry.Payload())
			return HandleDead
		}
		got.Add(1)
		close(done)
		return HandleAck
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	if _, err := components.Publisher.AddBytes(ctx, "demo", []byte("hello")); err != nil {
		t.Fatalf("AddBytes: %v", err)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for consume")
	}
	if got.Load() != 1 {
		t.Fatalf("got=%d want 1", got.Load())
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		pending, err := client.XPending(ctx, "demo", "g1").Result()
		if err == nil && pending.Count == 0 {
			return
		}
		if time.Now().After(deadline) {
			count := int64(-1)
			if err == nil {
				count = pending.Count
			}
			t.Fatalf("pending not cleared, err=%v count=%d", err, count)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConsumer_RetryLeavesPELAndContinues(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	zero := int64(0)
	cfg := Config{
		DefaultMaxLen:   &zero,
		BlockMS:         100,
		Count:           10,
		ClaimMinIdleMS:  5000,
		ClaimIntervalMS: 5000,
	}
	components, err := NewComponents(t.Context(), cfg, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var retrySeen atomic.Bool
	secondDone := make(chan struct{})
	err = components.Consumer.Start(ctx, "c-retry", GroupConfig{
		Stream:   "orders",
		Group:    "g-retry",
		Consumer: "w1",
		Start:    "0",
	}, func(_ context.Context, entry Entry) HandleResult {
		switch string(entry.Payload()) {
		case "first":
			retrySeen.Store(true)
			return HandleRetry
		case "second":
			close(secondDone)
			return HandleAck
		default:
			return HandleDead
		}
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	if _, err := components.Publisher.AddBytes(ctx, "orders", []byte("first")); err != nil {
		t.Fatalf("AddBytes first: %v", err)
	}
	if _, err := components.Publisher.AddBytes(ctx, "orders", []byte("second")); err != nil {
		t.Fatalf("AddBytes second: %v", err)
	}

	select {
	case <-secondDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for second message; Retry should not block consumer")
	}
	if !retrySeen.Load() {
		t.Fatal("expected first message to be handled with Retry")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		pending, err := client.XPending(ctx, "orders", "g-retry").Result()
		if err == nil && pending.Count >= 1 {
			return
		}
		if time.Now().After(deadline) {
			count := int64(-1)
			if err == nil {
				count = pending.Count
			}
			t.Fatalf("expected first message to remain in PEL, err=%v count=%d", err, count)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConsumer_Dead(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	zero := int64(0)
	cfg := Config{
		DefaultMaxLen:   &zero,
		BlockMS:         100,
		Count:           10,
		ClaimMinIdleMS:  5000,
		ClaimIntervalMS: 5000,
	}
	components, err := NewComponents(t.Context(), cfg, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	err = components.Consumer.Start(ctx, "c-dead", GroupConfig{
		Stream:   "orders",
		Group:    "g-dead",
		Consumer: "w1",
		Start:    "0",
	}, func(_ context.Context, entry Entry) HandleResult {
		entry.Values[PayloadField] = "converted"
		delete(entry.Values, "_original_id")
		entry.Values["scratch"] = "transient"
		close(done)
		return HandleDead
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// 业务字段与旧版扁平 meta 名冲突时仍应保留业务值
	if _, err := components.Publisher.Add(ctx, "orders", map[string]string{
		PayloadField:   "bad",
		"_original_id": "biz-keep",
		"_dead_from":   "biz-keep",
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for handler")
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		msgs, err := client.XRange(ctx, "orders_dead", "-", "+").Result()
		if err == nil && len(msgs) >= 1 {
			msg := msgs[0]
			if _, added := msg.Values["scratch"]; added || msg.Values[PayloadField] != "bad" {
				t.Fatalf("死信被处理器修改: %v", msg.Values)
			}
			if got, _ := msg.Values["_original_id"].(string); got != "biz-keep" {
				t.Fatalf("_original_id overwritten: %q", got)
			}
			if got, _ := msg.Values["_dead_from"].(string); got != "biz-keep" {
				t.Fatalf("_dead_from overwritten: %q", got)
			}
			metaRaw, _ := msg.Values[DeadMetaField].(string)
			if metaRaw == "" {
				t.Fatal("expected DeadMetaField in dead message")
			}
			var meta deadMeta
			if err := json.Unmarshal([]byte(metaRaw), &meta); err != nil {
				t.Fatalf("unmarshal meta: %v", err)
			}
			if meta.Stream != "orders" || meta.OriginalID == "" {
				t.Fatalf("unexpected meta: %+v", meta)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("dead stream empty, err=%v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestConsumer_BatchAckClearsPending(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	zero := int64(0)
	cfg := Config{
		DefaultMaxLen:   &zero,
		BlockMS:         100,
		Count:           10,
		ClaimMinIdleMS:  5000,
		ClaimIntervalMS: 5000,
	}
	components, err := NewComponents(t.Context(), cfg, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const n = 5
	var got atomic.Int32
	done := make(chan struct{})
	err = components.Consumer.Start(ctx, "c-batch", GroupConfig{
		Stream:   "batch",
		Group:    "g-batch",
		Consumer: "w1",
		Start:    "0",
	}, func(_ context.Context, _ Entry) HandleResult {
		if got.Add(1) == n {
			close(done)
		}
		return HandleAck
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	for i := 0; i < n; i++ {
		if _, err := components.Publisher.AddBytes(ctx, "batch", []byte("m")); err != nil {
			t.Fatalf("AddBytes: %v", err)
		}
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for batch consume")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		pending, err := client.XPending(ctx, "batch", "g-batch").Result()
		if err == nil && pending.Count == 0 {
			return
		}
		if time.Now().After(deadline) {
			count := int64(-1)
			if err == nil {
				count = pending.Count
			}
			t.Fatalf("batch pending not cleared, err=%v count=%d", err, count)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAckWithRetry_GivesUpWhenRedisUnavailable(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	cleanup()

	c := &consumer{
		client: client,
		cfg: resolvedGroupConfig{
			streamKey: "s",
			group:     "g",
		},
	}
	begin := time.Now()
	err := c.ackWithRetry(context.Background(), delivery{id: "1-0", attempt: 1})
	if err != nil {
		t.Fatalf("ackWithRetry: %v", err)
	}
	// client closed 视为不可恢复，应立即放弃
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("ackWithRetry took too long: %v", elapsed)
	}
}

func TestConsumer_StopTimeoutWhenHandlerBlocks(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	zero := int64(0)
	components, err := NewComponents(t.Context(), Config{
		DefaultMaxLen:   &zero,
		BlockMS:         100,
		ClaimIntervalMS: 60_000,
		StopTimeoutMS:   100,
	}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}

	ctx := context.Background()
	started := make(chan struct{})
	release := make(chan struct{})
	err = components.Consumer.Start(ctx, "c-block", GroupConfig{
		Stream:   "block",
		Group:    "g-block",
		Consumer: "w1",
		Start:    "0",
	}, func(_ context.Context, _ Entry) HandleResult {
		close(started)
		<-release // 故意不响应 ctx，模拟阻塞 I/O
		return HandleAck
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := components.Publisher.AddBytes(ctx, "block", []byte("x")); err != nil {
		t.Fatalf("AddBytes: %v", err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for handler start")
	}

	begin := time.Now()
	if err := components.Consumer.Stop("c-block"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("Stop took too long: %v", elapsed)
	}

	// Stop 超时后同 id 不可再 Start（orphan 仍存活）
	err = components.Consumer.Start(ctx, "c-block", GroupConfig{
		Stream:   "block",
		Group:    "g-block",
		Consumer: "w1",
		Start:    "0",
	}, func(_ context.Context, _ Entry) HandleResult {
		return HandleAck
	})
	if err == nil {
		t.Fatal("expected Start to fail while orphan consumer still running")
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		err = components.Consumer.Start(ctx, "c-block", GroupConfig{
			Stream:   "block",
			Group:    "g-block",
			Consumer: "w2",
			Start:    "0",
		}, func(_ context.Context, _ Entry) HandleResult {
			return HandleAck
		})
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected Start to succeed after orphan exits, last err=%v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConsumer_StartFailsAfterClose(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	zero := int64(0)
	components, err := NewComponents(t.Context(), Config{
		DefaultMaxLen: &zero,
		BlockMS:       100,
	}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}

	if err := components.Consumer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := components.Consumer.Close(); err != nil {
		t.Fatalf("Close idempotent: %v", err)
	}

	err = components.Consumer.Start(context.Background(), "after-close", GroupConfig{
		Stream:   "s",
		Group:    "g",
		Consumer: "w",
		Start:    "0",
	}, func(_ context.Context, _ Entry) HandleResult {
		return HandleAck
	})
	if err == nil {
		t.Fatal("expected Start to fail after Close")
	}
}

func TestConsumer_StartFailsWhenRedisUnavailable(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	cleanup() // 关闭底层连接，使后续命令失败

	zero := int64(0)
	components, err := NewComponents(t.Context(), Config{
		DefaultMaxLen: &zero,
	}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	err = components.Consumer.Start(context.Background(), "c-fail", GroupConfig{
		Stream:   "s",
		Group:    "g",
		Consumer: "w",
		Start:    "0",
	}, func(_ context.Context, _ Entry) HandleResult {
		return HandleAck
	})
	if err == nil {
		t.Fatal("expected Start to fail when Redis unavailable")
	}
}

func TestConsumer_StartSucceedsWhenGroupExists(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	ctx := context.Background()
	if err := client.XGroupCreateMkStream(ctx, "exists", "g1", "0").Err(); err != nil {
		t.Fatalf("precreate group: %v", err)
	}

	zero := int64(0)
	components, err := NewComponents(t.Context(), Config{
		DefaultMaxLen: &zero,
		BlockMS:       100,
	}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	err = components.Consumer.Start(ctx, "c-exists", GroupConfig{
		Stream:   "exists",
		Group:    "g1",
		Consumer: "w1",
		Start:    "0",
	}, func(_ context.Context, _ Entry) HandleResult {
		return HandleAck
	})
	if err != nil {
		t.Fatalf("Start with existing group: %v", err)
	}
}

func TestConsumer_RunPanicExitsWithoutDeadlock(t *testing.T) {
	t.Parallel()

	// 以 nil client 构造 run 体内 panic，确认退出不依赖外部取消。
	c := &consumer{
		cfg: resolvedGroupConfig{
			streamKey:     "panic",
			group:         "g-panic",
			consumer:      "w1",
			count:         1,
			block:         10 * time.Millisecond,
			claimMinIdle:  time.Millisecond,
			claimInterval: 10 * time.Millisecond,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }() // run 体内的 panic 预期穿透 defer 栈向外传播，测试侧接住
		_ = c.run(ctx, func(_ context.Context, _ Entry) HandleResult { return HandleAck })
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("run panic 后未退出")
	}
}

func TestConsumer_ClaimPending(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	ctx := context.Background()
	stream := "claim-demo"
	group := "g-claim"
	if err := client.XGroupCreateMkStream(ctx, stream, group, "0").Err(); err != nil {
		t.Fatalf("create group: %v", err)
	}
	id, err := client.XAdd(ctx, &redisv9.XAddArgs{
		Stream: stream,
		Values: map[string]any{PayloadField: "x"},
	}).Result()
	if err != nil {
		t.Fatalf("XAdd: %v", err)
	}
	_, err = client.XReadGroup(ctx, &redisv9.XReadGroupArgs{
		Group:    group,
		Consumer: "old-worker",
		Streams:  []string{stream, ">"},
		Count:    1,
	}).Result()
	if err != nil {
		t.Fatalf("XReadGroup: %v", err)
	}
	// XAUTOCLAIM 的 idle 按墙钟计算，ClaimMinIdleMS 为 1，稍等即可认领
	time.Sleep(20 * time.Millisecond)

	zero := int64(0)
	cfg := Config{
		DefaultMaxLen:   &zero,
		BlockMS:         100,
		Count:           10,
		ClaimMinIdleMS:  1,
		ClaimIntervalMS: 50,
	}
	components, err := NewComponents(t.Context(), cfg, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	var m telemetry.Meter
	runCtx, cancel := context.WithCancel(m.Bind(t.Context()))
	defer cancel()

	done := make(chan string, 1)
	err = components.Consumer.Start(runCtx, "claimer", GroupConfig{
		Stream:       stream,
		Group:        group,
		Consumer:     "new-worker",
		Start:        "0",
		ClaimMinIdle: time.Millisecond,
	}, func(_ context.Context, entry Entry) HandleResult {
		done <- entry.ID
		return HandleAck
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	select {
	case got := <-done:
		if got != id {
			t.Fatalf("claimed id=%s want %s", got, id)
		}
		if got := m.Snapshot().StreamRetries; got != 1 {
			t.Fatalf("retries=%d", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for claim")
	}
}

// 首轮认领返回 Retry 后，即使没有新消息，下一轮也应按认领间隔重试。
func TestConsumer_ClaimLoopTickerReclaimsPending(t *testing.T) {
	t.Parallel()
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	ctx := context.Background()
	stream := "reclaim-tick"
	group := "g-reclaim-tick"
	if err := client.XGroupCreateMkStream(ctx, stream, group, "0").Err(); err != nil {
		t.Fatalf("create group: %v", err)
	}
	id, err := client.XAdd(ctx, &redisv9.XAddArgs{
		Stream: stream,
		Values: map[string]any{PayloadField: "x"},
	}).Result()
	if err != nil {
		t.Fatalf("XAdd: %v", err)
	}
	_, err = client.XReadGroup(ctx, &redisv9.XReadGroupArgs{
		Group:    group,
		Consumer: "old-worker",
		Streams:  []string{stream, ">"},
		Count:    1,
	}).Result()
	if err != nil {
		t.Fatalf("XReadGroup: %v", err)
	}
	// XAUTOCLAIM 的 idle 按墙钟计算，稍等使消息空闲时长超过 ClaimMinIdle
	time.Sleep(100 * time.Millisecond)

	zero := int64(0)
	cfg := Config{
		DefaultMaxLen:   &zero,
		BlockMS:         10000,
		Count:           10,
		ClaimMinIdleMS:  30,
		ClaimIntervalMS: 100,
	}
	components, err := NewComponents(t.Context(), cfg, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	deliveries := make(map[string]int)
	reclaimed := make(chan string, 1)
	err = components.Consumer.Start(runCtx, "claimer-tick", GroupConfig{
		Stream:   stream,
		Group:    group,
		Consumer: "w1",
		Start:    "0",
	}, func(_ context.Context, entry Entry) HandleResult {
		mu.Lock()
		deliveries[entry.ID]++
		n := deliveries[entry.ID]
		mu.Unlock()
		if n == 1 {
			// 首次投递不确认，留在 PEL 等待下一轮回收。
			return HandleRetry
		}
		select {
		case reclaimed <- entry.ID:
		default:
		}
		return HandleAck
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	select {
	case got := <-reclaimed:
		if got != id {
			t.Fatalf("claimed id=%s want %s", got, id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for periodic reclaim")
	}

	// 二次投递并 ACK 后 PEL 应清空
	deadline := time.Now().Add(2 * time.Second)
	for {
		pending, err := client.XPending(ctx, stream, group).Result()
		if err == nil && pending.Count == 0 {
			return
		}
		if time.Now().After(deadline) {
			count := int64(-1)
			if err == nil {
				count = pending.Count
			}
			t.Fatalf("pending not cleared after periodic reclaim, err=%v count=%d", err, count)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
