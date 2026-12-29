package kafkaplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
)

const PublisherName = "kafka-publisher"

func PublisherDefinition() plugin.Definition {
	return plugin.Configured(PublisherName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.PublisherEnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".publisher_enabled=false")
		}
		confirmed := c.RequiredAcks == nil || *c.RequiredAcks != 0
		provides := []plugin.Port{broker.Publish.Port()}
		if confirmed {
			provides = append(provides, broker.Confirmed.Port())
		}
		return plugin.Spec{
			Enabled:  true,
			Provides: provides,
			New: func() plugin.Unit {
				r := &plugin.Resource{}
				r.Open = func(ctx context.Context, s plugin.Scope) error {
					pub, err := kafka.NewPublisher(ctx, c.ToPublisherConfig())
					if err != nil {
						return err
					}
					r.Release = func(context.Context) error { return pub.Close() }
					if err = plugin.Provide(s, broker.Publish, pub); err != nil || !confirmed {
						return err
					}
					if err = kafka.RequireBrokerAck(pub); err != nil {
						return err
					}
					return plugin.Provide(s, broker.Confirmed, pub)
				}
				return r
			},
		}
	})
}
