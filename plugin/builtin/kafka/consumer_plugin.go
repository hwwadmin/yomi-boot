package kafkaplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
)

const ConsumerName = "kafka-consumer"

func ConsumerDefinition() plugin.Definition {
	return plugin.Configured(ConsumerName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.ConsumerEnabledOrDefault() {
			return plugin.Disabled("kafka.consumer_enabled=false")
		}
		return plugin.Spec{
			Enabled:  true,
			Provides: []plugin.Port{broker.Consumers.Port()},
			New: func() plugin.Unit {
				r := &plugin.Resource{}
				r.Open = func(ctx context.Context, s plugin.Scope) error {
					manager, err := kafka.NewConsumerManager(ctx, c.ToConsumerManagerConfig())
					if err != nil {
						return err
					}
					r.Release = manager.CloseContext
					return plugin.Provide[kafka.Subscriptions](s, broker.Consumers, struct{ kafka.Subscriptions }{manager})
				}
				return r
			},
		}
	}).ActivatedBy(SectionKey + ".consumer_enabled")
}
