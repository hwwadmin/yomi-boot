package httprecordplugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
)

func builder(t *testing.T, body string) *app.Builder {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("http_record:\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	b := app.New(app.Options{ConfigPath: path})
	if err := b.Section(ConfigSection); err != nil {
		t.Fatal(err)
	}
	if err := b.Use(Definition()); err != nil {
		t.Fatal(err)
	}
	return b
}

type producer struct {
	service  httprecord.HttpRecordService
	produced chan struct{}
}

func (p *producer) Init(_ context.Context, s plugin.Scope) error {
	p.service = plugin.MustGet(s, records.Service)
	return nil
}

func (p *producer) Start(_ context.Context, g plugin.Tasks) error {
	return g.Loop("write", func(w plugin.Work) error {
		for range 20 {
			p.service.Handle(w.Active, &httprecord.HttpRecord{TraceParent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", Path: "/demo"})
		}
		close(p.produced)
		<-w.Intake.Done()
		return nil
	})
}
func (*producer) Close(context.Context) error { return nil }

func TestMemoryConsumerRoundTripAndDrain(t *testing.T) {
	b := builder(t, "  enabled: true\n  provider: memory\n  memory: {workers: 2, queue_size: 32}\n")
	p := &producer{produced: make(chan struct{})}
	received := make(chan string, 20)
	release := make(chan struct{})
	handler := plugin.Fixed("sink", plugin.Value(records.Handler, nil, func(context.Context, plugin.Scope) (httprecord.RecordHandler, error) {
		return func(ctx context.Context, r *httprecord.HttpRecord) httprecord.RecordHandleResult {
			<-release
			if traceid.FromContext(ctx) != r.TraceParent {
				t.Error("traceparent lost")
			}
			received <- r.Path
			return httprecord.HandleOK()
		}, nil
	}, nil))
	if err := b.Use(handler, plugin.Fixed("producer", plugin.Spec{Enabled: true, Requires: []plugin.Port{records.Service.Port()}, New: func() plugin.Unit { return p }})); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	select {
	case <-p.produced:
	case <-ctx.Done():
		t.Fatal(r.Snapshot())
	}
	r.RequestStop(nil)
	close(release)
	if err = r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if len(received) != 20 {
		t.Fatalf("drained %d of 20", len(received))
	}
}

func TestProviderDependencies(t *testing.T) {
	for _, tc := range []struct{ body, key string }{
		{"  enabled: true\n  provider: memory\n", "record.handler"},
		{"  enabled: true\n  provider: kafka\n  consumer: {enabled: false}\n", "kafka.publish"},
		{"  enabled: true\n  provider: redis_stream\n  consumer: {enabled: false}\n", "stream.publish"},
	} {
		_, err := builder(t, tc.body).Build(t.Context())
		if !errors.Is(err, app.ErrMissing) || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: %v", tc.key, err)
		}
	}
}

func TestRedisConsumerName(t *testing.T) {
	name := redisConsumerName("")
	if !strings.HasPrefix(name, "httprecord-") {
		t.Fatalf("消费者名 = %q，期望以 httprecord- 开头", name)
	}
}

// TestResolveConsumerGroupID 验证消费组显式配置优先、未配置按应用名派生
func TestResolveConsumerGroupID(t *testing.T) {
	cases := []struct {
		name       string
		configured string
		appName    string
		want       string
	}{
		{name: "显式配置优先", configured: " custom-group ", appName: "demo", want: "custom-group"},
		{name: "按应用名派生", appName: "demo", want: "demo-httprecord"},
		{name: "应用名为空退化为 httprecord", want: "httprecord"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveConsumerGroupID(tc.configured, tc.appName); got != tc.want {
				t.Fatalf("resolveConsumerGroupID() = %q，期望 %q", got, tc.want)
			}
		})
	}
}

func TestMemoryConsumerWaitsForReadiness(t *testing.T) {
	b := builder(t, "  enabled: true\n  provider: memory\n")
	called := make(chan struct{}, 1)
	sink := plugin.Fixed("sink", plugin.Value(records.Handler, nil, func(context.Context, plugin.Scope) (httprecord.RecordHandler, error) {
		return func(context.Context, *httprecord.HttpRecord) httprecord.RecordHandleResult {
			called <- struct{}{}
			return httprecord.HandleOK()
		}, nil
	}, nil))
	send := plugin.Fixed("writer", plugin.Spec{Enabled: true, Requires: []plugin.Port{records.Service.Port()}, New: func() plugin.Unit {
		return &plugin.Resource{Open: func(ctx context.Context, s plugin.Scope) error {
			plugin.MustGet(s, records.Service).Handle(ctx, &httprecord.HttpRecord{Path: "/early"})
			return nil
		}}
	}})
	if err := b.Use(send, sink); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// 没有入口，启动检查之后必须回滚。已入队记录全部记作丢弃。
	if err = r.Run(t.Context()); !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "discarded 1") || len(called) != 0 || r.Snapshot().Components.RecordDiscarded != 1 {
		t.Fatalf("calls=%d err=%v", len(called), err)
	}
}
