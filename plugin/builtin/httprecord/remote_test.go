package httprecordplugin_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/component/core/task"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
	"github.com/hwwadmin/yomi-boot/plugin"
	httprecordplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/httprecord"
	"github.com/hwwadmin/yomi-boot/plugin/builtin/httprecord/kafkarecord"
	"github.com/hwwadmin/yomi-boot/plugin/builtin/httprecord/streamrecord"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

func recordBuilder(t *testing.T, settings string, backends ...httprecordplugin.Backend) *app.Builder {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("http_record: {"+settings+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := app.New(app.Options{ConfigPath: path})
	if err := b.Section(httprecordplugin.ConfigSection); err != nil {
		t.Fatal(err)
	}
	if err := b.Use(httprecordplugin.Definitions(backends...)...); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRecordRoles(t *testing.T) {
	for _, tc := range []struct {
		settings, want string
		kind           error
	}{
		{"enabled: true, provider: kafka", "kafka.publish", app.ErrMissing},
		{"enabled: true, provider: redis_stream", "stream.publish", app.ErrMissing},
		{"provider: kafka, consumer: {enabled: true}", "kafka.subscriptions", app.ErrMissing},
		{"provider: redis_stream, consumer: {enabled: true}", "stream.subscriptions", app.ErrMissing},
		{"provider: memory, consumer: {enabled: true}", "consumer.enabled", app.ErrConfig},
		{"enabled: true, provider: memory, consumer: {enabled: false}", "consumer.enabled", app.ErrConfig},
		{"middleware_enabled: true", "middleware_enabled", app.ErrConfig},
		{"enabled: true, middleware_enabled: true", "middleware_enabled", app.ErrConfig},
	} {
		t.Run(tc.settings, func(t *testing.T) {
			_, err := recordBuilder(t, tc.settings, kafkarecord.Backend(), streamrecord.Backend()).Build(t.Context())
			if !errors.Is(err, tc.kind) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %s, got %v", tc.want, err)
			}
		})
	}
	for _, backends := range [][]httprecordplugin.Backend{nil, {kafkarecord.Backend(), kafkarecord.Backend()}} {
		_, err := recordBuilder(t, "provider: kafka, enabled: true", backends...).Build(t.Context())
		if !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "backend") {
			t.Fatal(err)
		}
	}
}

// 发布者的刷盘任务即使声明为业务入口，也没有订阅远端记录。
func TestPublisherWorkerCannotReplaceSubscription(t *testing.T) {
	b := recordBuilder(t, "provider: kafka, enabled: true, consumer: {enabled: true}", kafkarecord.Backend())
	if err := b.Remove(httprecordplugin.ConsumerName); err != nil {
		t.Fatal(err)
	}
	spec := plugin.Spec{Enabled: true, Entry: plugin.Worker, Provides: []plugin.Port{records.Service.Port()}, New: func() plugin.Unit { panic("plan only") }}
	publisher := plugin.Fixed(httprecordplugin.Name, spec).ActivatedBy("http_record.enabled")
	if err := b.Replace(httprecordplugin.Name, publisher); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Build(t.Context()); !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "consumer.enabled") {
		t.Fatalf("missing subscription accepted: %v", err)
	}
}

func TestCustomBackend(t *testing.T) {
	var publisher, consumer int
	custom := httprecordplugin.Backend{
		Provider: " Custom ",
		Publisher: func(httprecord.Config) (plugin.Spec, error) {
			publisher++
			return plugin.Value(records.Service, nil, func(context.Context, plugin.Scope) (accesslog.Service, error) {
				return nil, errors.New("Build must not open resources")
			}, nil), nil
		},
		Consumer: func(httprecord.Config) (plugin.Spec, error) {
			consumer++
			return plugin.Spec{}, errors.New("custom subscription needs a group")
		},
	}
	if _, err := recordBuilder(t, "provider: CUSTOM, enabled: true", custom).Build(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := recordBuilder(t, "provider: custom, consumer: {enabled: true}", custom).Build(t.Context()); !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "custom subscription") {
		t.Fatal(err)
	}
	if publisher != 1 || consumer != 1 {
		t.Fatalf("factory calls: publisher=%d consumer=%d", publisher, consumer)
	}
}

func TestBackendSelection(t *testing.T) {
	for _, tc := range []struct {
		body, want string
		kind       error
	}{
		{"provider: unknown, enabled: true", "unknown", app.ErrConfig},
		{"provider: kafka, enabled: true, memory: {workers: -1}, consumer: {max_retry: -1}", "kafka.publish", app.ErrMissing},
		{"provider: kafka, consumer: {enabled: true, max_retry: -1}", "max_retry", app.ErrConfig},
		{"provider: redis_stream, enabled: true, consumer: {enabled: false, stream_start: invalid}", "stream.publish", app.ErrMissing},
		{"provider: redis_stream, consumer: {enabled: true, stream_start: invalid}", "stream_start", app.ErrConfig},
		{"provider: redis_stream, consumer: {enabled: true, max_retry: -1}, max_request_body_size: -1", "stream.subscriptions", app.ErrMissing},
		{"enabled: true, memory: {workers: -1}", "workers", app.ErrConfig},
		{"enabled: true, consumer: {enabled: true, max_retry: -1}", "record.handler", app.ErrMissing},
	} {
		t.Run(tc.body, func(t *testing.T) {
			_, err := recordBuilder(t, tc.body, kafkarecord.Backend(), streamrecord.Backend()).Build(t.Context())
			if !errors.Is(err, tc.kind) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %s (%v), got %v", tc.want, tc.kind, err)
			}
		})
	}
}

func TestRemovedRecordConsumer(t *testing.T) {
	for _, remove := range []bool{false, true} {
		b := recordBuilder(t, "provider: kafka, enabled: true, consumer: {enabled: true}", kafkarecord.Backend())
		id := httprecordplugin.ConsumerName
		if remove {
			if err := b.Remove(id); err != nil {
				t.Fatal(err)
			}
		} else {
			blank := plugin.Fixed(id, plugin.Spec{Enabled: true, New: func() plugin.Unit { return &plugin.Resource{} }})
			if err := b.Replace(id, blank.ActivatedBy("http_record.consumer.enabled")); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := b.Build(t.Context()); !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "consumer.enabled") {
			t.Fatal(err)
		}
	}
}

const (
	parent  = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	payload = `{"path":"/test","traceparent":"` + parent + `"}`
)

type kafkaSub struct{}

func (kafkaSub) Subscribe(_ context.Context, g task.Gate, id string, c kafka.ConsumerConfig, handler kafka.ConsumeHandler) error {
	if id != "httprecord" || len(c.Topics) != 1 || c.Topics[0] != "test-log" || c.GroupID != "worker-httprecord" || c.MaxHandlerRetries == nil || *c.MaxHandlerRetries != 0 {
		return fmt.Errorf("subscription %s %+v", id, c)
	}
	return g.Serve(id, func(w task.Work) error {
		if err := task.WaitReady(w.Intake, g.Ready()); err != nil {
			return err
		}
		if handler(w.Active, kafka.Message{Value: []byte(payload)}) != kafka.ConsumeOK {
			return errors.New("no Kafka ack")
		}
		<-w.Intake.Done()
		return nil
	})
}

type streamSub struct{}

func (streamSub) Subscribe(_ context.Context, g task.Gate, id string, c redisstream.GroupConfig, handler redisstream.Handler) error {
	if id != "httprecord" || c.Stream != "test-log" || c.Group != "worker-httprecord" || !strings.HasPrefix(c.Consumer, "worker-") || c.Start != "$" {
		return fmt.Errorf("subscription %s %+v", id, c)
	}
	return g.Serve(id, func(w task.Work) error {
		if err := task.WaitReady(w.Intake, g.Ready()); err != nil {
			return err
		}
		if handler(w.Active, redisstream.Entry{Values: map[string]string{redisstream.PayloadField: payload}}) != redisstream.HandleAck {
			return errors.New("no Stream ack")
		}
		<-w.Intake.Done()
		return nil
	})
}

func provide[T any](id string, k plugin.Key[T], v T) plugin.Definition {
	return plugin.Fixed(id, plugin.Value(k, nil, func(context.Context, plugin.Scope) (T, error) { return v, nil }, nil))
}

func TestStandaloneRecordConsumer(t *testing.T) {
	for _, tc := range []struct {
		backend httprecordplugin.Backend
		sub     plugin.Definition
	}{
		{kafkarecord.Backend(), provide[kafka.Subscriptions]("reader", broker.Consumers, kafkaSub{})},
		{streamrecord.Backend(), provide[redisstream.Subscriptions]("reader", stream.Consumers, streamSub{})},
	} {
		t.Run(tc.backend.Provider, func(t *testing.T) {
			b := recordBuilder(t, "provider: "+tc.backend.Provider+", kafka_topic: test-log, stream: test-log, consumer: {enabled: true, max_retry: 0, stream_start: '$'}", tc.backend)
			if err := b.Remove(httprecordplugin.Name); err != nil {
				t.Fatal(err)
			}
			var runtime *app.Runtime
			var received bool
			handler := func(ctx context.Context, r *accesslog.Record) accesslog.Result {
				received = r.Path == "/test" && traceid.FromContext(ctx) == parent
				runtime.RequestStop(nil)
				return accesslog.HandleOK()
			}
			if err := b.Use(tc.sub, provide[appctx.AppCtx]("app", base.App, appctx.NewAppCtx("worker", "", "")), provide[accesslog.Handler]("sink", records.Handler, handler)); err != nil {
				t.Fatal(err)
			}
			var err error
			runtime, err = b.Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if runtime.Plan().Providers[records.Service.Port().Name()] != "" {
				t.Fatal("consumer declared a publisher")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err = runtime.Run(ctx); err != nil || !received {
				t.Fatalf("received=%t err=%v", received, err)
			}
		})
	}
}

type kafkaSender struct {
	kafka.Sender
	destination string
}

func (s *kafkaSender) PublishAsync(_ context.Context, req kafka.PublishRequest) error {
	s.destination = req.Topic
	return nil
}

type streamSender struct {
	redisstream.Sender
	destination string
}

func (s *streamSender) AddJSONAsync(_ context.Context, stream string, _ any) error {
	s.destination = stream
	return nil
}

func TestStandaloneRecordPublisher(t *testing.T) {
	k, r := &kafkaSender{}, &streamSender{}
	for _, tc := range []struct {
		backend     httprecordplugin.Backend
		sender      plugin.Definition
		destination *string
	}{
		{kafkarecord.Backend(), provide[kafka.Sender]("writer", broker.Publish, k), &k.destination},
		{streamrecord.Backend(), provide[redisstream.Sender]("writer", stream.Publish, r), &r.destination},
	} {
		t.Run(tc.backend.Provider, func(t *testing.T) {
			b := recordBuilder(t, "enabled: true, provider: "+tc.backend.Provider+", kafka_topic: test-log, stream: test-log", tc.backend)
			if err := b.Remove(httprecordplugin.ConsumerName); err != nil {
				t.Fatal(err)
			}
			var runtime *app.Runtime
			send := plugin.Job("send", []plugin.Port{records.Service.Port()}, func(s plugin.Scope) plugin.StartFunc {
				service := plugin.MustGet(s, records.Service)
				return func(_ context.Context, g plugin.Tasks) error {
					return g.Loop("once", func(w plugin.Work) error {
						service.Handle(w.Active, &accesslog.Record{Path: "/test"})
						runtime.RequestStop(nil)
						return nil
					})
				}
			})
			if err := b.Use(tc.sender, send); err != nil {
				t.Fatal(err)
			}
			var err error
			runtime, err = b.Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err = runtime.Run(ctx); err != nil || *tc.destination != "test-log" {
				t.Fatalf("destination=%s err=%v", *tc.destination, err)
			}
		})
	}
}
