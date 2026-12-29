package boot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/plugin"
	loggerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/logger"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
	"github.com/hwwadmin/yomi-boot/plugin/contract/events"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

type testSink chan string

func (s testSink) Log(_ context.Context, level logger.Level, msg string, kv ...any) {
	if msg == "probe.custom" || level == logger.LevelAccess {
		s <- fmt.Sprint(level, " ", msg, " ", kv)
	}
}

func TestStandardCustomLogSink(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sink := make(testSink, 8)
	inst := startInstance(t, ctx, "custom", "UTC", func(b *app.Builder) {
		d := plugin.Fixed("logger", plugin.Value(base.Log, []plugin.Port{base.Masking.Port()}, func(_ context.Context, s plugin.Scope) (plugin.ContextBinder, error) {
			return logger.Binding{Sink: sink, Masking: plugin.MustGet(s, base.Masking)}, nil
		}, nil))
		if err := b.Replace("logger", d); err != nil {
			t.Fatal(err)
		}
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, inst.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	for _, want := range []string{"info probe.custom", "access "} {
		select {
		case got := <-sink:
			if !strings.HasPrefix(got, want) || !strings.Contains(got, "traceparent") || strings.Contains(got, "unmasked-value") || want == "info probe.custom" && !strings.Contains(got, "masked-custom") {
				t.Fatal(got)
			}
		case <-ctx.Done():
			t.Fatal("missing", want)
		}
	}
}

func extensionPlan(t *testing.T, yaml string, remove ...string) (app.Plan, error) {
	t.Helper()
	b := standard(t, 8082, "snowflake: {worker_id: 1}\n"+yaml)
	for _, id := range remove {
		if err := b.Remove(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Use(server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) { return server.Routing{}, nil })); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		return app.Plan{}, err
	}
	return r.Plan(), nil
}

func TestSharedSectionsAndIndependentProviders(t *testing.T) {
	const redis = "redis: {enabled: true, addr: 'localhost:6379'}\n"
	const streams = redis + "redis_stream: {consumer_enabled: true}\n"
	p, err := extensionPlan(t, streams, "http.guard", "http.listen", "redis-lock", "redisstream-publisher")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []plugin.Port{cache.Client.Port(), cache.Service.Port(), stream.Consumers.Port(), base.App.Port(), base.Location.Port()} {
		if p.Providers[k.Name()] == "" {
			t.Fatal(k, p.Providers)
		}
	}
	for _, k := range []plugin.Port{cache.Locks.Port(), stream.Publish.Port()} {
		if p.Providers[k.Name()] != "" {
			t.Fatal(k, p.Providers)
		}
	}
	for _, id := range []string{"http.guard", "http.listen"} {
		if slices.Contains(p.CloseOrder, id) {
			t.Fatal(p.CloseOrder)
		}
	}
	if _, err = extensionPlan(t, "", "timezone"); !errors.Is(err, app.ErrMissing) {
		t.Fatal(err)
	}
	if _, err = extensionPlan(t, streams, "redisstream-publisher", "redisstream-consumer"); !errors.Is(err, app.ErrConfig) {
		t.Fatal(err)
	}
	if _, err = extensionPlan(t, redis+"redis_stream: {consumer_enabled: true, block_ms: 15000}\n"); !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "redisstream-consumer") {
		t.Fatal(err)
	}
}

func TestOutboxWithoutScheduler(t *testing.T) {
	const cfg = `db: {enabled: true, type: mysql, host: localhost, port: 3306, user: demo, database: demo, max_open_conns: 5, max_idle_conns: 2, conn_max_lifetime_minutes: 10, conn_max_idle_time_minutes: 5}
event: {publisher_enabled: true}
`
	p, err := extensionPlan(t, cfg, "event-scheduler")
	if err != nil {
		t.Fatal(err)
	}
	if p.Providers[events.Publisher.Port().Name()] != "event-publisher" || p.Providers[events.Receiver.Port().Name()] != "" {
		t.Fatal(p.Providers)
	}
}

type replacementLocks struct{}

func (replacementLocks) GetLock(string, ...distlock.LockOption) distlock.Lock { return nil }

func TestIndependentLocationAndLockReplacement(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	inst := startInstance(t, ctx, "custom-deps", "Asia/Shanghai", func(b *app.Builder) {
		loc := plugin.Fixed("timezone", plugin.Value(base.Location, nil, func(context.Context, plugin.Scope) (*time.Location, error) { return time.UTC, nil }, nil))
		if err := b.Replace("timezone", loc); err != nil {
			t.Fatal(err)
		}
		locks := plugin.Fixed("redis-lock", plugin.Value(cache.Locks, nil, func(context.Context, plugin.Scope) (distlock.DistLockFactory, error) { return replacementLocks{}, nil }, nil))
		if err := b.Replace("redis-lock", locks); err != nil {
			t.Fatal(err)
		}
		check := plugin.Fixed("check-deps", plugin.Spec{Enabled: true, Requires: []plugin.Port{base.Location.Port(), base.App.Port(), cache.Locks.Port()}, New: func() plugin.Unit {
			return &plugin.Resource{Open: func(_ context.Context, s plugin.Scope) error {
				if plugin.MustGet(s, base.Location) != time.UTC || plugin.MustGet(s, base.App).Name() != "custom-deps" || plugin.MustGet(s, cache.Locks) != (replacementLocks{}) {
					return errors.New("replacement not injected")
				}
				return nil
			}}
		}})
		if err := b.Use(check); err != nil {
			t.Fatal(err)
		}
	})
	if _, found := inst.r.Plan().Providers[cache.Client.Port().Name()]; found {
		t.Fatal("custom locks opened a Redis client")
	}
}

func TestAccessRemovalUsesNestedActivationKey(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "log.yml")
		yaml := fmt.Sprintf(`log:
  dir: logs
  rotation: {max_size_mb: 1, retention_days: 1, max_backups: 1, max_total_mb: 1}
  access: {enabled: %t}
`, enabled)
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, section := range []func() config.Section{
			loggerplugin.ConfigSection,
			loggerplugin.HTTPConfigSection(server.Layers),
		} {
			b := app.New(app.Options{ConfigPath: path})
			if err := b.Section(section); err != nil {
				t.Fatal(err)
			}
			for _, d := range standardMiddleware() {
				if d.ID != "http.access" {
					continue
				}
				if err := b.Use(d); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.Remove("http.access"); err != nil {
				t.Fatal(err)
			}
			_, err := b.Build(t.Context())
			if enabled && (!errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "log.access.enabled")) || !enabled && err != nil {
				t.Fatal(enabled, err)
			}
		}
	}
}

func TestStreamRoleSelection(t *testing.T) {
	const redis = "redis: {enabled: true, addr: 'localhost:6379'}\n"
	for _, tc := range []struct{ flags, enabled, disabled string }{
		{"publisher_enabled: true, block_ms: -1", "redisstream-publisher", "redisstream-consumer"},
		{"consumer_enabled: true, publish_worker: {work_num: -1}", "redisstream-consumer", "redisstream-publisher"},
	} {
		cfg := redis + "redis_stream: {" + tc.flags + "}\n"
		p, err := extensionPlan(t, cfg)
		if err != nil || !slices.Contains(p.CloseOrder, tc.enabled) || slices.Contains(p.CloseOrder, tc.disabled) {
			t.Fatal(tc, err, p)
		}
		if _, err := extensionPlan(t, cfg, tc.enabled); !errors.Is(err, app.ErrConfig) {
			t.Fatal(tc, err)
		}
	}
}

func TestHTTPDefaultRoles(t *testing.T) {
	for _, tc := range []struct{ id, key string }{{"http.access", "log.access.enabled"}, {"http.cors", "cors.enabled"}} {
		if _, err := extensionPlan(t, "", tc.id); !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), tc.key) {
			t.Fatalf("removing default %s: %v", tc.id, err)
		}
	}
}
