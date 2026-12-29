package httprecord

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
)

// TestMemoryHttpRecordService_QueueFullDrops 验证队列满时 Handle 不阻塞并丢弃
func TestMemoryHttpRecordService_QueueFullDrops(t *testing.T) {
	t.Parallel()

	svc := NewMemoryHttpRecordService(1)
	defer svc.Close()

	svc.Handle(context.Background(), &accesslog.Record{TraceParent: "a", Path: "/a", Method: "GET"})

	done := make(chan struct{})
	go func() {
		svc.Handle(context.Background(), &accesslog.Record{TraceParent: "b", Path: "/b", Method: "GET"})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Handle blocked when queue is full")
	}
}

// TestStartMemoryRecordConsumer 验证内存队列消费端点能处理入队记录
func TestStartMemoryRecordConsumer(t *testing.T) {
	t.Parallel()

	svc := NewMemoryHttpRecordService(8)
	defer svc.Close()

	var got atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := StartMemoryRecordConsumer(ctx, svc, MemoryRecordConsumerConfig{Workers: 2}, func(_ context.Context, record *accesslog.Record) accesslog.Result {
		if record.TraceParent == "ok" {
			got.Add(1)
			wg.Done()
		}
		return accesslog.HandleOK()
	})
	if err != nil {
		t.Fatalf("StartMemoryRecordConsumer() error = %v", err)
	}

	svc.Handle(context.Background(), &accesslog.Record{TraceParent: "ok", Path: "/ok", Method: "GET"})

	waitDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(waitDone)
	}()

	select {
	case <-waitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for memory consumer")
	}

	if got.Load() != 1 {
		t.Fatalf("handled count = %d, want 1", got.Load())
	}
}

// TestStartMemoryRecordConsumer_DuplicateStart 验证重复启动失败
func TestStartMemoryRecordConsumer_DuplicateStart(t *testing.T) {
	t.Parallel()

	svc := NewMemoryHttpRecordService(4)
	defer svc.Close()

	ctx := context.Background()
	handler := func(_ context.Context, _ *accesslog.Record) accesslog.Result {
		return accesslog.HandleOK()
	}
	if err := StartMemoryRecordConsumer(ctx, svc, MemoryRecordConsumerConfig{Workers: 1}, handler); err != nil {
		t.Fatalf("first StartMemoryRecordConsumer() error = %v", err)
	}
	if err := StartMemoryRecordConsumer(ctx, svc, MemoryRecordConsumerConfig{Workers: 1}, handler); err == nil {
		t.Fatal("second StartMemoryRecordConsumer() error = nil, want already started")
	}
}

func TestStartMemoryRecordConsumer_RejectsBadArgs(t *testing.T) {
	svc := NewMemoryHttpRecordService(1)
	t.Cleanup(svc.Close)
	handler := func(context.Context, *accesslog.Record) accesslog.Result { return accesslog.HandleOK() }

	if err := StartMemoryRecordConsumer(context.Background(), svc, MemoryRecordConsumerConfig{Workers: 1}, nil); err == nil {
		t.Fatal("空 handler 应失败")
	}
	if err := StartMemoryRecordConsumer(context.Background(), svc, MemoryRecordConsumerConfig{}, handler); err == nil {
		t.Fatal("协程数小于等于 0 应失败")
	}
	if err := StartMemoryRecordConsumer(context.TODO(), svc, MemoryRecordConsumerConfig{Workers: 1}, handler); err != nil {
		t.Fatalf("合法上下文下消费器应能启动: %v", err)
	}
}

func TestMemoryWorker_CanceledCtxAndNilRecord(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	cancel()
	svc := NewMemoryHttpRecordService(1)
	t.Cleanup(svc.Close)
	if err := StartMemoryRecordConsumer(parent, svc, MemoryRecordConsumerConfig{Workers: 1}, func(context.Context, *accesslog.Record) accesslog.Result {
		t.Fatal("已取消的上下文不应消费记录")
		return accesslog.HandleOK()
	}); err != context.Canceled {
		t.Fatalf("取消后启动错误 = %v", err)
	}

	live := NewMemoryHttpRecordService(1)
	t.Cleanup(live.Close)
	live.queue <- nil
	if err := StartMemoryRecordConsumer(context.Background(), live, MemoryRecordConsumerConfig{Workers: 1}, func(context.Context, *accesslog.Record) accesslog.Result {
		t.Fatal("空记录应跳过")
		return accesslog.HandleOK()
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
}

func TestMemoryHandle_RecoversClosedQueue(t *testing.T) {
	svc := NewMemoryHttpRecordService(1)
	t.Cleanup(svc.Close)
	close(svc.queue)
	svc.Handle(context.Background(), &accesslog.Record{Method: "GET", Path: "/closed"})
}

func TestMemoryClose_NilReceiver(t *testing.T) {
	var svc *MemoryHttpRecordService
	svc.Close()
}

func TestMemoryConsumerCanRestartUntilServiceCloses(t *testing.T) {
	svc := NewMemoryHttpRecordService(4)
	defer svc.Close()
	cfg := MemoryRecordConsumerConfig{Workers: 1}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	if err := StartMemoryRecordConsumer(ctx, svc, cfg, func(context.Context, *accesslog.Record) accesslog.Result {
		close(started)
		<-release
		return accesslog.HandleOK()
	}); err != nil {
		t.Fatal(err)
	}
	svc.Handle(ctx, &accesslog.Record{})
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("消费者未启动")
	}
	cancel()
	delivered := make(chan struct{}, 1)
	start := func() error {
		return StartMemoryRecordConsumer(context.Background(), svc, cfg, func(context.Context, *accesslog.Record) accesslog.Result {
			delivered <- struct{}{}
			return accesslog.HandleOK()
		})
	}
	if err := start(); err == nil {
		t.Error("旧处理器未退出时不应重启")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := start(); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	svc.Handle(context.Background(), &accesslog.Record{})
	select {
	case <-delivered:
	case <-time.After(time.Second):
		t.Fatal("重启后未收到记录")
	}
	svc.Close()
	if err := start(); err == nil {
		t.Fatal("关闭后不允许重新启动")
	}
	closed := NewMemoryHttpRecordService(1)
	closed.Close()
	if err := StartMemoryRecordConsumer(context.Background(), closed, cfg, func(context.Context, *accesslog.Record) accesslog.Result { return accesslog.HandleOK() }); err == nil {
		t.Fatal("已关闭的服务不能启动消费者")
	}
}

func TestMemoryQueueSnapshotsReusedRecordAndHeaders(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	svc := NewMemoryHttpRecordService(4)
	defer svc.Close()
	headers := map[string]string{"trace": "a"}
	r := &accesslog.Record{Path: "/first", StatusCode: 201, RequestHeaders: headers}
	svc.Handle(ctx, r)
	r.Path, r.StatusCode, headers["trace"] = "/second", 503, "b"
	svc.Handle(ctx, r)
	svc.Handle(ctx, &accesslog.Record{Path: "/third", RequestHeaders: headers})
	headers["trace"] = "changed"
	svc.Handle(ctx, &accesslog.Record{Path: "/empty"})
	results := make(chan accesslog.Record, 4)
	if err := StartMemoryRecordConsumer(ctx, svc, MemoryRecordConsumerConfig{Workers: 2}, func(_ context.Context, r *accesslog.Record) accesslog.Result {
		results <- *r
		return accesslog.HandleOK()
	}); err != nil {
		t.Fatal(err)
	}
	got := make(map[string]accesslog.Record)
	for range 4 {
		select {
		case item := <-results:
			got[item.Path] = item
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if len(got) != 4 || got["/first"].StatusCode != 201 || got["/first"].RequestHeaders["trace"] != "a" ||
		got["/second"].StatusCode != 503 || got["/second"].RequestHeaders["trace"] != "b" ||
		got["/third"].RequestHeaders["trace"] != "b" || got["/empty"].RequestHeaders != nil {
		t.Fatalf("消费记录应保留各自入队时的值: %+v", got)
	}
}

// 让第一条处理阻塞，确保第二条在队列、第三条因队列满被拒绝。
func TestMemoryRecordAccounting(t *testing.T) {
	for _, force := range []bool{true, false} {
		svc := NewMemoryHttpRecordService(1)
		entered, release := make(chan struct{}), make(chan struct{})
		if err := StartMemoryRecordConsumer(t.Context(), svc, MemoryRecordConsumerConfig{Workers: 1}, func(ctx context.Context, record *accesslog.Record) accesslog.Result {
			if record.Path == "/first" {
				close(entered)
				<-release
				return accesslog.HandleRetry()
			}
			return accesslog.HandleOK()
		}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		svc.Handle(ctx, &accesslog.Record{Path: "/first"})
		select {
		case <-entered:
		case <-ctx.Done():
			cancel()
			t.Fatal(ctx.Err())
		}
		svc.Handle(ctx, &accesslog.Record{Path: "/second"})
		svc.Handle(ctx, &accesslog.Record{Path: "/third"})
		if got := svc.Stats(); got.Pending != 1 || got.Processing != 1 || got.RejectedFull != 1 {
			t.Error(got)
		}
		if force {
			svc.Close()
		}
		close(release)
		if force {
			if err := svc.Wait(ctx); err != nil {
				t.Error(err)
			}
		} else if err := svc.Drain(ctx); err != nil {
			t.Error(err)
		}
		svc.Handle(ctx, &accesslog.Record{})
		cancel()
		svc.Close()
		expected := MemoryStats{Accepted: 2, RejectedFull: 1, RejectedClosed: 1, Failed: 1}
		if force {
			expected.Discarded = 1
		} else {
			expected.Succeeded = 1
		}
		if got := svc.Stats(); got != expected {
			t.Errorf("got %+v want %+v", got, expected)
		}
	}
}
