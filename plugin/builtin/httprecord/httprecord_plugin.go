package httprecordplugin

import (
	"context"
	"fmt"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/internal/telemetry"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
)

const (
	Name         = "httprecord"
	ConsumerName = "httprecord-consumer"
)

// Backend 分别在 Build 阶段校验并生成发布和订阅计划。未选中的角色不会调用工厂。
type Backend struct {
	Provider  string
	Publisher func(httprecord.Config) (plugin.Spec, error)
	Consumer  func(httprecord.Config) (plugin.Spec, error)
}

// Definitions 按规范化的名称注册后端。内存队列自带本地消费者，只有远端订阅拥有消费开关。
func Definitions(backends ...Backend) []plugin.Definition {
	registry, err := register(backends)
	return []plugin.Definition{
		definition(Name, "enabled", func(c BootConfig) (plugin.Spec, error) {
			if !c.Enabled {
				return plugin.Disabled("http_record.enabled=false"), nil
			}
			if err != nil {
				return plugin.Spec{}, err
			}
			cfg := c.ToConfig()
			provider := cfg.ProviderOrDefault()
			build := registry[provider].Publisher
			if build == nil {
				return plugin.Spec{}, fmt.Errorf("http_record: missing publisher backend %q", provider)
			}
			return build(cfg)
		}),
		definition(ConsumerName, "consumer.enabled", func(c BootConfig) (plugin.Spec, error) {
			if !c.subscribe() {
				return plugin.Disabled("no remote record subscription"), nil
			}
			if err != nil {
				return plugin.Spec{}, err
			}
			cfg := c.ToConfig()
			provider := cfg.ProviderOrDefault()
			build := registry[provider].Consumer
			if build == nil {
				return plugin.Spec{}, fmt.Errorf("http_record: missing consumer backend %q", provider)
			}
			return build(cfg)
		}),
	}
}

func register(backends []Backend) (map[string]Backend, error) {
	registry := map[string]Backend{httprecord.ProviderMemory: {Publisher: memorySpec}}
	for _, b := range backends {
		key := strings.ToLower(strings.TrimSpace(b.Provider))
		if key == "" {
			return nil, fmt.Errorf("http_record: empty backend name")
		}
		if _, found := registry[key]; found {
			return nil, fmt.Errorf("http_record: duplicate backend %q", key)
		}
		registry[key] = b
	}
	return registry, nil
}

func definition(id, key string, selectSpec func(BootConfig) (plugin.Spec, error)) plugin.Definition {
	d := plugin.Definition{ID: id, Sections: []string{SectionKey}, Decide: func(c *config.Config) (plugin.Spec, error) {
		if !c.Has(SectionKey) {
			return plugin.Disabled("http_record section removed"), nil
		}
		return selectSpec(*config.MustSection[BootConfig](c, SectionKey))
	}}
	return d.ActivatedBy(SectionKey + "." + key)
}

// 内存队列与消费协程由同一实例持有，不单独充当应用入口。
func memorySpec(cfg httprecord.Config) (plugin.Spec, error) {
	if err := cfg.Memory.Validate(); err != nil {
		return plugin.Spec{}, err
	}
	return plugin.Spec{
		Enabled:  true,
		Provides: []plugin.Port{records.Service.Port()},
		Requires: []plugin.Port{records.Handler.Port()},
		New:      func() plugin.Unit { return &memoryUnit{cfg: cfg.Memory} },
	}, nil
}

type memoryUnit struct {
	cfg     httprecord.MemoryConfig
	handler accesslog.Handler
	memory  *httprecord.MemoryHttpRecordService
}

func (u *memoryUnit) Init(_ context.Context, s plugin.Scope) error {
	u.handler = withTraceparent(plugin.MustGet(s, records.Handler))
	u.memory = httprecord.NewMemoryHttpRecordService(u.cfg.QueueSizeOrDefault())
	return plugin.Provide(s, records.Service, accesslog.Service(u.memory))
}

func (u *memoryUnit) Start(_ context.Context, g plugin.Tasks) error {
	cfg := httprecord.MemoryRecordConsumerConfig{Ready: g.Ready(), Workers: u.cfg.WorkersOrDefault()}
	return httprecord.StartMemoryRecordConsumer(g.Active(), u.memory, cfg, u.handler)
}

func (u *memoryUnit) Drain(ctx context.Context) error { return u.memory.Drain(ctx) }

func (u *memoryUnit) Stop(ctx context.Context) error {
	u.memory.Close()
	return u.memory.Wait(ctx)
}

func (u *memoryUnit) Close(ctx context.Context) error {
	if u.memory != nil {
		u.memory.Close()
		if stats := u.memory.Stats(); stats.Discarded != 0 {
			if m := telemetry.From(ctx); m != nil {
				m.RecordDiscarded.Add(uint64(stats.Discarded))
			}
			return fmt.Errorf("httprecord: discarded %d queued records", stats.Discarded)
		}
	}
	return nil
}
