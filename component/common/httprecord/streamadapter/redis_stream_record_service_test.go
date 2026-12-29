package streamadapter

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/httprecord/internal/recordwire"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
)

// TestRedisStreamHttpRecordService_Handle 验证异步写入 Redis Stream
func TestRedisStreamHttpRecordService_Handle(t *testing.T) {
	t.Parallel()

	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	components, err := redisstream.NewComponents(t.Context(), redisstream.Config{}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	const stream = "httprecord.test"
	svc := NewRedisStreamHttpRecordService(components.Publisher, stream)
	svc.Handle(context.Background(), &accesslog.Record{
		TraceParent: "t-1",
		Method:      "GET",
		Path:        "/ping",
	})

	deadline := time.Now().Add(2 * time.Second)
	var payload []byte
	for time.Now().Before(deadline) {
		msgs, err := client.XRange(context.Background(), stream, "-", "+").Result()
		if err != nil {
			t.Fatalf("XRange: %v", err)
		}
		if len(msgs) > 0 {
			raw, _ := msgs[0].Values[redisstream.PayloadField].(string)
			payload = []byte(raw)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(payload) == 0 {
		t.Fatal("timeout waiting for redis stream message")
	}

	var wire recordwire.Record
	if err := json.Unmarshal(payload, &wire); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if wire.TraceParent != "t-1" || wire.Path != "/ping" {
		t.Fatalf("wire = %+v, want traceId=t-1 path=/ping", wire)
	}
}

func TestRecordConsumerStartsAtOldestUnlessExplicitlyLatest(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	components, err := redisstream.NewComponents(t.Context(), redisstream.Config{BlockMS: 100}, client)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = components.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, tc := range []struct{ stream, start, want string }{
		{"all", "", "before"}, {"latest", "$", "after"},
	} {
		send := func(path string) {
			t.Helper()
			_, err := components.Publisher.AddJSON(ctx, tc.stream, recordwire.FromRecord(&accesslog.Record{Method: "GET", Path: path}))
			if err != nil {
				t.Fatal(err)
			}
		}
		send("before")
		got := make(chan string, 2)
		err := StartRedisStreamRecordConsumer(ctx, components.Consumer, tc.stream, RedisStreamRecordConsumerConfig{
			Stream: tc.stream, Group: "records", Consumer: "worker", Start: tc.start,
		}, func(_ context.Context, r *accesslog.Record) accesslog.Result {
			got <- r.Path
			return accesslog.HandleOK()
		})
		if err != nil {
			t.Fatal(err)
		}
		send("after")
		select {
		case first := <-got:
			if first != tc.want {
				t.Fatalf("start=%q got=%s want=%s", tc.start, first, tc.want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := (httprecord.Config{Provider: httprecord.ProviderRedisStream, Consumer: httprecord.ConsumerConfig{StreamStart: "invalid"}}).Validate(); err == nil {
		t.Fatal("非法起点应在启动前拒绝")
	}
}

// TestStartRedisStreamRecordConsumer 验证消费端点反序列化并委托 handler
func TestStartRedisStreamRecordConsumer(t *testing.T) {
	t.Parallel()

	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	components, err := redisstream.NewComponents(t.Context(), redisstream.Config{}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	const stream = "httprecord.consume"
	got := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err = StartRedisStreamRecordConsumer(ctx, components.Consumer, RedisStreamConsumerID, RedisStreamRecordConsumerConfig{
		Stream:   stream,
		Group:    "httprecord-test",
		Consumer: "c1",
	}, func(_ context.Context, record *accesslog.Record) accesslog.Result {
		got <- record.TraceParent
		return accesslog.HandleOK()
	})
	if err != nil {
		t.Fatalf("StartRedisStreamRecordConsumer: %v", err)
	}

	svc := NewRedisStreamHttpRecordService(components.Publisher, stream)
	svc.Handle(context.Background(), &accesslog.Record{TraceParent: "consume-1", Method: "POST", Path: "/api"})

	select {
	case traceID := <-got:
		if traceID != "consume-1" {
			t.Fatalf("traceId = %q, want consume-1", traceID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for redis stream consumer")
	}
}

// TestMapRecordHandlerResultToRedisStream 验证 accesslog.Result 到 Redis Stream HandleResult 的映射
func TestMapRecordHandlerResultToRedisStream(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   accesslog.Result
		want redisstream.HandleResult
	}{
		{name: "ok", in: accesslog.HandleOK(), want: redisstream.HandleAck},
		{name: "retry", in: accesslog.HandleRetry(), want: redisstream.HandleRetry},
		{name: "drop", in: accesslog.HandleDrop(), want: redisstream.HandleDead},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := mapRecordHandlerResultToRedisStream(tc.in); got != tc.want {
				t.Fatalf("mapRecordHandlerResultToRedisStream() = %v, want %v", got, tc.want)
			}
		})
	}
}

// blockingStreamPublisher 阻塞到投递上下文结束的 Redis Stream 发布器桩
type blockingStreamPublisher struct{}

// Add 空实现
func (blockingStreamPublisher) Add(context.Context, string, map[string]string) (string, error) {
	return "", nil
}

// AddBytes 空实现
func (blockingStreamPublisher) AddBytes(context.Context, string, []byte) (string, error) {
	return "", nil
}

// AddJSON 空实现
func (blockingStreamPublisher) AddJSON(context.Context, string, any) (string, error) { return "", nil }

// AddAsync 空实现
func (blockingStreamPublisher) AddAsync(context.Context, string, map[string]string) error {
	return nil
}

// AddBytesAsync 空实现
func (blockingStreamPublisher) AddBytesAsync(context.Context, string, []byte) error { return nil }

// AddJSONAsync 阻塞到投递上下文结束
func (blockingStreamPublisher) AddJSONAsync(ctx context.Context, _ string, _ any) error {
	<-ctx.Done()
	return ctx.Err()
}

// Close 空实现
func (blockingStreamPublisher) Close() error { return nil }

// TestRedisStreamRecordHandleBudget 验证发布阻塞时投递只等独立短预算
func TestRedisStreamRecordHandleBudget(t *testing.T) {
	svc := NewRedisStreamHttpRecordService(blockingStreamPublisher{}, "s")

	start := time.Now()
	svc.Handle(context.Background(), &accesslog.Record{TraceParent: "budget", Method: "GET", Path: "/x"})
	elapsed := time.Since(start)

	if elapsed < recordwire.PublishBudget/2 {
		t.Fatalf("投递应等待预算，实际耗时 %v", elapsed)
	}
	if elapsed > recordwire.PublishBudget+2*time.Second {
		t.Fatalf("投递阻塞超出预算: %v", elapsed)
	}
}

func TestMapRecordHandlerResultToRedisStream_UnknownStatus(t *testing.T) {
	unknown := accesslog.Result{Status: accesslog.Status(99)}
	if got := mapRecordHandlerResultToRedisStream(unknown); got != redisstream.HandleDead {
		t.Fatalf("未知状态应记 Redis Stream 死信: %v", got)
	}
}

func TestStartRedisStreamRecordConsumer_RejectsBadArgs(t *testing.T) {
	handler := func(context.Context, *accesslog.Record) accesslog.Result { return accesslog.HandleOK() }
	consumer := nopRedisConsumer{}
	valid := RedisStreamRecordConsumerConfig{Stream: "s", Group: "g", Consumer: "c"}

	if err := StartRedisStreamRecordConsumer(context.Background(), consumer, "id", valid, nil); err == nil {
		t.Fatal("空 handler 应失败")
	}
	if err := StartRedisStreamRecordConsumer(context.Background(), consumer, "id", RedisStreamRecordConsumerConfig{Group: "g", Consumer: "c"}, handler); err == nil {
		t.Fatal("空 stream 应失败")
	}
	if err := StartRedisStreamRecordConsumer(context.Background(), consumer, "id", RedisStreamRecordConsumerConfig{Stream: "s", Consumer: "c"}, handler); err == nil {
		t.Fatal("空消费组应失败")
	}
	if err := StartRedisStreamRecordConsumer(context.Background(), consumer, "id", RedisStreamRecordConsumerConfig{Stream: "s", Group: "g"}, handler); err == nil {
		t.Fatal("空消费者名应失败")
	}
}

type nopRedisConsumer struct{}

func (nopRedisConsumer) Start(context.Context, string, redisstream.GroupConfig, redisstream.Handler) error {
	return nil
}
func (nopRedisConsumer) Stop(string) error { return nil }
func (nopRedisConsumer) StopAll() error    { return nil }
func (nopRedisConsumer) Close() error      { return nil }
