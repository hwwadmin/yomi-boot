package httprecordplugin

import (
	"context"
	"fmt"

	"github.com/hwwadmin/yomi-boot/component/core/accesslog"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/internal/telemetry"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

const Name = "httprecord"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled("http_record.enabled=false")
		}
		cfg := c.ToConfig()
		consume := cfg.ProviderOrDefault() == httprecord.ProviderMemory || cfg.Consumer.EnabledOrDefault()
		spec := plugin.Spec{
			Enabled:  true,
			Provides: []plugin.Port{records.Service.Port()},
			New:      func() plugin.Unit { return &unit{cfg: cfg, consume: consume} },
		}
		if consume {
			spec.Requires = append(spec.Requires, records.Handler.Port())
		}
		// 内存队列由服务自身排空和回收，不单独充当应用入口。
		if cfg.ProviderOrDefault() == httprecord.ProviderMemory {
			return spec
		}
		pub, sub := broker.Publish.Port(), broker.Consumers.Port()
		if cfg.ProviderOrDefault() == httprecord.ProviderRedisStream {
			pub, sub = stream.Publish.Port(), stream.Consumers.Port()
		}
		spec.Requires = append(spec.Requires, pub)
		if consume {
			spec.Entry = plugin.Worker
			spec.Requires = append(spec.Requires, sub, base.App.Port())
		}
		return spec
	})
}

type unit struct {
	cfg             httprecord.Config
	consume         bool
	handler         accesslog.Handler
	memory          *httprecord.MemoryHttpRecordService
	kafka           kafka.Subscriptions
	stream          redisstream.Subscriptions
	group, consumer string
}

func (u *unit) Init(_ context.Context, s plugin.Scope) error {
	if u.consume {
		u.handler = plugin.MustGet(s, records.Handler)
		if u.cfg.ProviderOrDefault() != httprecord.ProviderMemory {
			name := plugin.MustGet(s, base.App).Name()
			u.group = resolveConsumerGroupID(u.cfg.Consumer.GroupID, name)
			u.consumer = redisConsumerName(name)
		}
	}
	var service accesslog.Service
	switch u.cfg.ProviderOrDefault() {
	case httprecord.ProviderMemory:
		u.memory = httprecord.NewMemoryHttpRecordService(u.cfg.Memory.QueueSizeOrDefault())
		service = u.memory
	case httprecord.ProviderKafka:
		service = httprecord.NewKafkaHttpRecordService(plugin.MustGet(s, broker.Publish), u.cfg.KafkaTopicOrDefault())
		if u.consume {
			u.kafka = plugin.MustGet(s, broker.Consumers)
		}
	case httprecord.ProviderRedisStream:
		service = httprecord.NewRedisStreamHttpRecordService(plugin.MustGet(s, stream.Publish), u.cfg.StreamOrDefault())
		if u.consume {
			u.stream = plugin.MustGet(s, stream.Consumers)
		}
	}
	return plugin.Provide(s, records.Service, service)
}

func (u *unit) Drain(ctx context.Context) error {
	if u.memory == nil {
		return nil
	}
	return u.memory.Drain(ctx)
}

func (u *unit) Stop(ctx context.Context) error {
	if u.memory == nil {
		return nil
	}
	u.memory.Close()
	return u.memory.Wait(ctx)
}

func (u *unit) Close(ctx context.Context) error {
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
