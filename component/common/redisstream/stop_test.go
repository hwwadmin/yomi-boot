package redisstream

import (
	"context"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
)

func TestStopReservesIDUntilExit(t *testing.T) {
	client, done := redistest.NewClient(t)
	defer done()
	m := NewConsumerManager(client, toRuntimeConfig(Config{BlockMS: 50, StopTimeoutMS: 1000}))
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := GroupConfig{Stream: "a", Group: "g", Consumer: "c", Start: "0"}
	started := make(chan struct{})
	oldCanceled, finish, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	if err := m.Start(ctx, "foo", cfg, func(c context.Context, _ Entry) HandleResult {
		close(started)
		<-c.Done()
		close(oldCanceled)
		<-finish
		return HandleAck
	}); err != nil {
		t.Fatal(err)
	}
	p := NewPublisher(client, RuntimeConfig{})
	if _, err := p.AddBytes(ctx, "a", []byte("first")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		close(finish)
		t.Fatal("未进入消息处理函数")
	}
	go func() { m.Stop("foo"); close(stopped) }()
	select {
	case <-oldCanceled:
	case <-ctx.Done():
		close(finish)
		t.Fatal("旧消费者未收到取消信号")
	}
	handler := func(context.Context, Entry) HandleResult { return HandleAck }
	if err := m.Start(ctx, "foo", cfg, handler); err == nil {
		t.Error("旧消费者停止期间不应允许同 ID 再次启动")
	}
	close(finish)
	<-stopped
	if err := m.Start(ctx, "foo", cfg, handler); err != nil {
		t.Fatalf("旧消费者退出后应允许重新启动: %v", err)
	}
}
