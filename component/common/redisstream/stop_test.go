package redisstream

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
)

func TestStopAllSharesDeadlineAndCloseWaitsForOrphans(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = 120 * time.Millisecond
		m := &ConsumerManager{
			stopTimeout: budget,
			entries:     make(map[string]*consumerEntry),
			orphans:     make(map[string]*consumerEntry),
		}
		entries := make(map[string]*consumerEntry)
		for _, id := range []string{"a", "b", "c"} {
			ctx, cancel := context.WithCancel(context.Background())
			e := &consumerEntry{ctx: ctx, cancel: cancel, done: make(chan struct{})}
			entries[id], m.entries[id] = e, e
		}
		go func() {
			<-entries["a"].ctx.Done()
			m.finish("a", entries["a"])
		}()
		// 阻塞的两个消费者共享一个期限。再次关闭时仍需等待上轮尚未退出的实例。
		for _, stop := range []func() error{m.StopAll, m.Close, m.Close} {
			start := time.Now()
			err := stop()
			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "[b c]") {
				t.Fatalf("超时需要报告未退出的 ID: %v", err)
			}
			if elapsed := time.Since(start); elapsed != budget {
				t.Fatalf("总耗时=%s 预算=%s", elapsed, budget)
			}
			for id, e := range entries {
				if e.ctx.Err() == nil {
					t.Fatalf("未通知 %s 停止", id)
				}
			}
		}
		m.finish("b", entries["b"])
		m.finish("c", entries["c"])
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStopReservesIDUntilExit(t *testing.T) {
	client, done := redistest.NewClient(t)
	defer done()
	m := NewConsumerManager(client, toRuntimeConfig(Config{BlockMS: 50, StopTimeoutMS: 1000}))
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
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
	go func() {
		if err := m.Stop("foo"); err != nil {
			t.Error(err)
		}
		close(stopped)
	}()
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

func TestRejectSourceAsDeadStream(t *testing.T) {
	m := &ConsumerManager{runtime: toRuntimeConfig(Config{KeyPrefix: "test:"})}
	cfg := GroupConfig{Stream: "work", DeadStream: " work ", Group: "g", Consumer: "c"}
	if _, err := m.resolveGroupConfig(cfg); err == nil {
		t.Fatal("不允许死信消息写回原流")
	}
	cfg.DeadStream = ""
	resolved, err := m.resolveGroupConfig(cfg)
	if err != nil || resolved.deadStreamKey != "test:work_dead" {
		t.Fatalf("默认死信流异常: %v, %v", resolved, err)
	}
}

func TestStopAcknowledgesOnlyCompletedEntries(t *testing.T) {
	client, done := redistest.NewClient(t)
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m := NewConsumerManager(client, toRuntimeConfig(Config{BlockMS: 50}))
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	pub := NewPublisher(client, RuntimeConfig{})
	for i := 0; i < 4; i++ {
		if _, err := pub.AddBytes(ctx, "batch", []byte("record")); err != nil {
			t.Fatal(err)
		}
	}
	var calls, canceled atomic.Int32
	first := make(chan struct{})
	err := m.Start(ctx, "b", GroupConfig{Stream: "batch", Consumer: "c", Group: "g", Start: "0", Count: 4}, func(c context.Context, e Entry) HandleResult {
		if c.Err() != nil {
			canceled.Add(1)
		}
		if calls.Add(1) == 1 {
			close(first)
			<-c.Done()
		}
		return HandleAck
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-first:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := m.Stop("b"); err != nil {
		t.Fatal(err)
	}
	p, err := client.XPending(ctx, "batch", "g").Result()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("calls=%d handler entered after cancel=%d pending=%d", calls.Load(), canceled.Load(), p.Count)
	if canceled.Load() > 0 || calls.Load() != 1 || p.Count != 3 {
		t.Error("invoked fresh handlers after stop")
	}
}
