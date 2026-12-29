// Redis Stream 记录服务边界测试
//
// @author zwei
package streamadapter

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/redis/go-redis/v9"
)

// TestRedisStreamServicePanics 验证 Redis Stream 服务的 Fail Fast
func TestRedisStreamServicePanics(t *testing.T) {
	cases := []struct {
		name      string
		publisher redisstream.PublisherService
		stream    string
	}{
		{name: "publisher 为空", publisher: nil, stream: "s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("%s 应 panic", tc.name)
				}
			}()
			NewRedisStreamHttpRecordService(tc.publisher, tc.stream)
		})
	}

	defer func() {
		if recover() == nil {
			t.Fatal("stream 为空应 panic")
		}
	}()
	// 用真实组件充当非 nil publisher
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	components, err := redisstream.NewComponents(t.Context(), redisstream.Config{}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()
	NewRedisStreamHttpRecordService(components.Publisher, "")
}

// TestRedisStreamServiceHandleNilRecord 验证空记录不发布
func TestRedisStreamServiceHandleNilRecord(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	components, err := redisstream.NewComponents(t.Context(), redisstream.Config{}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	svc := NewRedisStreamHttpRecordService(components.Publisher, "httprecord.nil")
	svc.Handle(context.Background(), nil)
}

// TestStartRedisStreamRecordConsumerDropsInvalid 验证空 payload 与非法 JSON 消息被丢弃
func TestStartRedisStreamRecordConsumerDropsInvalid(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	components, err := redisstream.NewComponents(t.Context(), redisstream.Config{}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	const stream = "httprecord.invalid"
	collected := make(chan *accesslog.Record, 4)
	if err := StartRedisStreamRecordConsumer(context.Background(), components.Consumer, RedisStreamConsumerID,
		RedisStreamRecordConsumerConfig{Stream: stream, Group: "invalid-group", Consumer: "c1"},
		func(_ context.Context, record *accesslog.Record) accesslog.Result {
			collected <- record
			return accesslog.HandleOK()
		}); err != nil {
		t.Fatalf("启动消费者失败: %v", err)
	}

	ctx := context.Background()
	// 无 payload 字段的消息
	if err := client.XAdd(ctx, &redis.XAddArgs{Stream: stream, Values: map[string]any{"other": "x"}}).Err(); err != nil {
		t.Fatalf("写入空 payload 消息失败: %v", err)
	}
	// payload 为非法 JSON 的消息
	if err := client.XAdd(ctx, &redis.XAddArgs{Stream: stream, Values: map[string]any{redisstream.PayloadField: "not-json"}}).Err(); err != nil {
		t.Fatalf("写入非法消息失败: %v", err)
	}
	// 空对象 wire（Method/Path/TraceParent 均空）应视为无效
	if err := client.XAdd(ctx, &redis.XAddArgs{Stream: stream, Values: map[string]any{redisstream.PayloadField: "{}"}}).Err(); err != nil {
		t.Fatalf("写入空 wire 消息失败: %v", err)
	}

	// 合法记录仍可正常消费
	svc := NewRedisStreamHttpRecordService(components.Publisher, stream)
	svc.Handle(ctx, &accesslog.Record{TraceParent: "valid-1", Method: "GET", Path: "/ok"})

	select {
	case record := <-collected:
		if record.TraceParent != "valid-1" {
			t.Fatalf("非法消息后应继续消费有效记录，实际 %+v", record)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待有效消费记录超时")
	}
}

// TestRedisStreamServiceHandlePublishError 验证发布失败仅告警不 panic
func TestRedisStreamServiceHandlePublishError(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	components, err := redisstream.NewComponents(t.Context(), redisstream.Config{}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	svc := NewRedisStreamHttpRecordService(failingStreamPublisher{}, "httprecord.pub-err")
	// 发布失败应仅告警
	svc.Handle(context.Background(), &accesslog.Record{TraceParent: "err-1", Method: "GET", Path: "/x"})
}

// failingStreamPublisher 始终发布失败的 Redis Stream 发布器桩
type failingStreamPublisher struct{}

// Add 返回预设错误
func (failingStreamPublisher) Add(context.Context, string, map[string]string) (string, error) {
	return "", errors.New("stream down")
}

// AddBytes 返回预设错误
func (failingStreamPublisher) AddBytes(context.Context, string, []byte) (string, error) {
	return "", errors.New("stream down")
}

// AddJSON 返回预设错误
func (failingStreamPublisher) AddJSON(context.Context, string, any) (string, error) {
	return "", errors.New("stream down")
}

// AddAsync 返回预设错误
func (failingStreamPublisher) AddAsync(context.Context, string, map[string]string) error {
	return errors.New("stream down")
}

// AddBytesAsync 返回预设错误
func (failingStreamPublisher) AddBytesAsync(context.Context, string, []byte) error {
	return errors.New("stream down")
}

// AddJSONAsync 返回预设错误
func (failingStreamPublisher) AddJSONAsync(context.Context, string, any) error {
	return errors.New("stream down")
}

// Close 空实现
func (failingStreamPublisher) Close() error { return nil }
