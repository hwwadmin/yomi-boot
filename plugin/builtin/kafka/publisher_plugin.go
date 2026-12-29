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
				return &publisherUnit{config: c.ToPublisherConfig(), confirmed: confirmed}
			},
		}
	}).ActivatedBy(SectionKey + ".publisher_enabled")
}

type publisherUnit struct {
	config    kafka.PublisherConfig
	confirmed bool
	pub       kafka.ManagedPublisher
}

// 保留确认语义，但不向调用方暴露 Close 和 Drain。
type sender struct{ kafka.Sender }

func (s sender) WaitsForAck() bool { return kafka.RequireBrokerAck(s.Sender) == nil }

func (u *publisherUnit) Init(ctx context.Context, s plugin.Scope) error {
	pub, err := kafka.NewPublisher(ctx, u.config)
	if err != nil {
		return err
	}
	u.pub = pub
	var port kafka.Sender = sender{pub}
	if err = plugin.Provide(s, broker.Publish, port); err != nil || !u.confirmed {
		return err
	}
	if err = kafka.RequireBrokerAck(port); err != nil {
		return err
	}
	return plugin.Provide(s, broker.Confirmed, port)
}

func (u *publisherUnit) Drain(ctx context.Context) error { return u.pub.Drain(ctx) }

func (u *publisherUnit) Close(context.Context) error {
	if u.pub == nil {
		return nil
	}
	return u.pub.Close()
}
