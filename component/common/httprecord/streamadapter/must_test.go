// HTTP 访问记录 Fail Fast 消费端点的单元测试
//
// @author zwei
package streamadapter

import (
	"context"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
)

// TestMustStartRedisStreamRecordConsumer 验证 Redis Stream 消费者 Fail Fast 与成功路径
func TestMustStartRedisStreamRecordConsumer(t *testing.T) {
	t.Run("nil 消费者应 panic", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("nil 消费者应 panic")
			}
		}()
		MustStartRedisStreamRecordConsumer(context.Background(), nil, RedisStreamConsumerID,
			RedisStreamRecordConsumerConfig{Stream: "s", Group: "g", Consumer: "c"},
			func(context.Context, *accesslog.Record) accesslog.Result { return accesslog.HandleOK() })
	})

	t.Run("成功启动并消费", func(t *testing.T) {
		client, cleanup := redistest.NewClient(t)
		defer cleanup()

		components, err := redisstream.NewComponents(t.Context(), redisstream.Config{}, client)
		if err != nil {
			t.Fatalf("NewComponents: %v", err)
		}
		defer func() { _ = components.Close() }()

		collected := make(chan *accesslog.Record, 4)
		MustStartRedisStreamRecordConsumer(context.Background(), components.Consumer, RedisStreamConsumerID,
			RedisStreamRecordConsumerConfig{Stream: "httprecord.must", Group: "must-group", Consumer: "c1"},
			func(_ context.Context, record *accesslog.Record) accesslog.Result {
				collected <- record
				return accesslog.HandleOK()
			})

		svc := NewRedisStreamHttpRecordService(components.Publisher, "httprecord.must")
		svc.Handle(context.Background(), &accesslog.Record{TraceParent: "rs-1", Method: "GET", Path: "/rs"})

		select {
		case record := <-collected:
			if record.TraceParent != "rs-1" {
				t.Fatalf("消费记录不符: %+v", record)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("等待 Redis Stream 消费记录超时")
		}
	})
}
