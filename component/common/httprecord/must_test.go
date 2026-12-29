// HTTP 访问记录 Fail Fast 消费端点的单元测试
//
// @author zwei
package httprecord

import (
	"context"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
)

// TestMustStartMemoryRecordConsumer 验证内存消费者 Fail Fast 与成功路径
func TestMustStartMemoryRecordConsumer(t *testing.T) {
	t.Run("nil 服务应 panic", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("nil 服务应 panic")
			}
		}()
		MustStartMemoryRecordConsumer(context.Background(), nil, MemoryRecordConsumerConfig{Workers: 1},
			func(context.Context, *accesslog.Record) accesslog.Result { return accesslog.HandleOK() })
	})

	t.Run("成功启动并消费", func(t *testing.T) {
		svc := NewMemoryHttpRecordService(8)
		defer svc.Close()

		collected := make(chan *accesslog.Record, 4)
		MustStartMemoryRecordConsumer(context.Background(), svc, MemoryRecordConsumerConfig{Workers: 1},
			func(_ context.Context, record *accesslog.Record) accesslog.Result {
				collected <- record
				return accesslog.HandleOK()
			})

		svc.Handle(context.Background(), &accesslog.Record{TraceParent: "mem-1", Method: "GET", Path: "/mem"})
		select {
		case record := <-collected:
			if record.TraceParent != "mem-1" {
				t.Fatalf("消费记录不符: %+v", record)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("等待内存消费记录超时")
		}
	})
}
