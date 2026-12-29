// 内存记录服务边界测试
//
// @author zwei
package httprecord

import (
	"context"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
)

// TestMemoryServiceBoundaries 验证内存服务的 Fail Fast 与空值/关闭边界
func TestMemoryServiceBoundaries(t *testing.T) {
	t.Run("queueSize 为 0 应 panic", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("queueSize 为 0 应 panic")
			}
		}()
		NewMemoryHttpRecordService(0)
	})

	t.Run("空记录与关闭后入队不 panic", func(t *testing.T) {
		svc := NewMemoryHttpRecordService(4)
		svc.Handle(context.Background(), nil)
		svc.Close()
		svc.Handle(context.Background(), &accesslog.Record{TraceParent: "closed"})
	})
}

// retryMemoryHandler 返回 Retry 结果的内存消费 handler，用于触发 Retry 告警分支
func retryMemoryHandler() accesslog.Handler {
	return func(context.Context, *accesslog.Record) accesslog.Result { return accesslog.HandleRetry() }
}

// TestMemoryConsumerRetryResultLogged 验证 handler 返回 Retry 时告警后丢弃且不 panic
func TestMemoryConsumerRetryResultLogged(t *testing.T) {
	svc := NewMemoryHttpRecordService(4)
	defer svc.Close()

	if err := StartMemoryRecordConsumer(context.Background(), svc, MemoryRecordConsumerConfig{Workers: 1}, retryMemoryHandler()); err != nil {
		t.Fatalf("启动消费者失败: %v", err)
	}
	svc.Handle(context.Background(), &accesslog.Record{TraceParent: "retry-1", Method: "GET", Path: "/retry"})
	// Retry 分支只打日志并丢弃，无暴露行为可断言；等待确保消费循环执行完毕不 panic
	time.Sleep(200 * time.Millisecond)
}

// panicMemoryHandler 触发 panic 的内存消费 handler
func panicMemoryHandler() accesslog.Handler {
	return func(context.Context, *accesslog.Record) accesslog.Result { panic("handler boom") }
}

// TestMemoryConsumerPanicRecovered 验证 handler panic 被捕获且消费循环存活
func TestMemoryConsumerPanicRecovered(t *testing.T) {
	svc := NewMemoryHttpRecordService(4)
	defer svc.Close()

	if err := StartMemoryRecordConsumer(context.Background(), svc, MemoryRecordConsumerConfig{Workers: 1}, panicMemoryHandler()); err != nil {
		t.Fatalf("启动消费者失败: %v", err)
	}
	svc.Handle(context.Background(), &accesslog.Record{TraceParent: "panic-1", Method: "GET", Path: "/panic"})
	time.Sleep(200 * time.Millisecond)

	// panic 后消费循环仍应存活：后续消息仍会被处理（返回 Retry 也仅告警）
	svc.Handle(context.Background(), &accesslog.Record{TraceParent: "after-panic", Method: "GET", Path: "/after"})
	time.Sleep(200 * time.Millisecond)
}
