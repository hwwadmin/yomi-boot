package httprecordplugin

import (
	"context"
	"fmt"
	"slices"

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

// Backend 声明一个远端适配器。发布与订阅独立装配，连接由对应的消息插件管理。
type Backend struct {
	Provider  string
	Publisher func(httprecord.Config) plugin.Spec
	Consumer  func(httprecord.Config) plugin.Spec
}

// Definitions 总是支持进程内队列。精简清单只需传入使用的远端适配器。
func Definitions(backends ...Backend) []plugin.Definition {
	backends = slices.Clone(backends)
	return []plugin.Definition{
		definition(Name, backends).ActivatedBy(SectionKey+".enabled", SectionKey+".consumer.enabled"),
		definition(ConsumerName, backends).ActivatedBy(SectionKey + ".consumer.enabled"),
	}
}

func definition(id string, backends []Backend) plugin.Definition {
	return plugin.Definition{ID: id, Sections: []string{SectionKey}, Decide: func(c *config.Config) (plugin.Spec, error) {
		if !c.Has(SectionKey) {
			return plugin.Disabled("http_record section removed"), nil
		}
		settings := config.MustSection[BootConfig](c, SectionKey)
		cfg := settings.ToConfig()
		provider := cfg.ProviderOrDefault()
		if id == ConsumerName {
			if !cfg.Consumer.EnabledOrDefault() || provider == httprecord.ProviderMemory {
				return plugin.Disabled("no remote record subscription"), nil
			}
		} else {
			if !settings.Enabled {
				return plugin.Disabled("http_record.enabled=false"), nil
			}
			if provider == httprecord.ProviderMemory {
				return memorySpec(cfg.Memory), nil
			}
		}
		return remote(id, provider, cfg, backends)
	}}
}

func remote(id, provider string, cfg httprecord.Config, backends []Backend) (plugin.Spec, error) {
	var build func(httprecord.Config) plugin.Spec
	for _, b := range backends {
		if b.Provider != provider {
			continue
		}
		if build != nil {
			return plugin.Spec{}, fmt.Errorf("http_record: duplicate backend %q", provider)
		}
		build = b.Publisher
		if id == ConsumerName {
			build = b.Consumer
		}
		if build == nil {
			return plugin.Spec{}, fmt.Errorf("http_record: backend %q does not implement %s", provider, id)
		}
	}
	if build == nil {
		return plugin.Spec{}, fmt.Errorf("http_record: missing backend for %q", provider)
	}
	return build(cfg), nil
}

// 内存队列与消费协程由同一实例持有，不单独充当应用入口。
func memorySpec(cfg httprecord.MemoryConfig) plugin.Spec {
	return plugin.Spec{
		Enabled:  true,
		Provides: []plugin.Port{records.Service.Port()},
		Requires: []plugin.Port{records.Handler.Port()},
		New:      func() plugin.Unit { return &memoryUnit{cfg: cfg} },
	}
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
