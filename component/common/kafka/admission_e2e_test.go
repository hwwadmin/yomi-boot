package kafka_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/common/kafka/kafkatest"
	"github.com/hwwadmin/yomi-boot/plugin"

	kg "github.com/segmentio/kafka-go"
)

// 核对真实消费组位点，暂停时普通重试不能耗尽额度，恢复后继续处理原消息。
func TestManagedKafkaPauseBeforeRetry(t *testing.T) {
	const topic = "pause-before-retry"
	broker := kafkatest.NewMockBroker(t, kafkatest.SeedTopics(1, topic))
	publishRaw(t, broker, topic, "order")
	cfg := broker.ConsumerConfig([]string{topic}, "pause-recovery")
	retries := 1
	cfg.MaxHandlerRetries = &retries
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var offline atomic.Bool
	dep := &plugin.MonitoredResource{Resource: plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}, Probe: func(context.Context) error {
		if offline.Load() {
			return errors.New("offline")
		}
		return nil
	}}
	var calls atomic.Int32
	var r *app.Runtime
	paused := make(chan struct{})
	consumer := &managedConsumer{connection: broker.ConsumerManagerConfig(), config: cfg, handler: func(_ context.Context, msg kafka.Message) kafka.ConsumeResult {
		if msg.Offset != 0 {
			t.Errorf("unexpected offset %d", msg.Offset)
		}
		if calls.Add(1) == 1 {
			offline.Store(true)
			for r.Snapshot().Admitting && ctx.Err() == nil {
				time.Sleep(time.Millisecond)
			}
			close(paused)
			return kafka.ConsumeRetry
		}
		if !r.Snapshot().Admitting {
			t.Error("retried during pause")
			return kafka.ConsumeRetry
		}
		r.RequestStop(nil)
		return kafka.ConsumeOK
	}}
	b := app.New(app.Options{HealthPolicies: map[string]app.HealthPolicy{"dep": app.Critical}, HealthInterval: 10 * time.Millisecond, PauseOnCriticalFailure: true})
	if err := b.Use(plugin.Fixed("dep", plugin.Spec{Enabled: true, New: func() plugin.Unit { return dep }}), plugin.Fixed("consumer", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return consumer }})); err != nil {
		t.Fatal(err)
	}
	var err error
	r, err = b.Build(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = r.Run(ctx) }()
	defer func() { r.RequestStop(nil); _ = r.Wait(t.Context()) }()
	select {
	case <-paused:
	case <-ctx.Done():
		t.Fatal(ctx.Err(), r.Snapshot())
	}
	probe := &kg.Client{Addr: kg.TCP(broker.Addr()), Timeout: 3 * time.Second}
	offset := func() int64 {
		t.Helper()
		res, err := probe.OffsetFetch(ctx, &kg.OffsetFetchRequest{GroupID: cfg.GroupID, Topics: map[string][]int{topic: {0}}})
		if err != nil || res.Error != nil || len(res.Topics[topic]) != 1 || res.Topics[topic][0].Error != nil {
			t.Fatal(err, res)
		}
		return res.Topics[topic][0].CommittedOffset
	}
	// 超过首次重试的最大抖动间隔。
	time.Sleep(800 * time.Millisecond)
	if got := offset(); got > 0 || calls.Load() != 1 {
		t.Fatalf("paused offset=%d calls=%d", got, calls.Load())
	}
	offline.Store(false)
	if err = r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if got := offset(); got != 1 || calls.Load() != 2 {
		t.Fatalf("resumed offset=%d calls=%d", got, calls.Load())
	}
}
