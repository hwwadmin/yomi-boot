package kafkaplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/event/kafkaadapter"
	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
	"github.com/hwwadmin/yomi-boot/plugin/contract/events"
)

const EventTransportName = "kafka-event-transport"

// EventTransportDefinition 可单独移除或替换，不影响其他 Kafka 发送者。
func EventTransportDefinition() plugin.Definition {
	return plugin.Configured(EventTransportName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.PublisherEnabledOrDefault() {
			return plugin.Disabled("kafka.publisher_enabled=false")
		}
		confirmed := c.RequiredAcks == nil || *c.RequiredAcks != 0
		outputs := []plugin.Port{events.Transport.Port()}
		if confirmed {
			outputs = append(outputs, events.Confirmed.Port())
		}
		return plugin.Spec{
			Enabled: true, OnDemand: true, Provides: outputs, Requires: []plugin.Port{broker.Publish.Port()},
			New: func() plugin.Unit { return eventTransport(confirmed) },
		}
	}).ActivatedBy()
}

func eventTransport(confirmed bool) plugin.Unit {
	return &plugin.Resource{Open: func(_ context.Context, s plugin.Scope) error {
		var transport wire.Transport = kafkaadapter.Transport{Sender: plugin.MustGet(s, broker.Publish)}
		if err := plugin.Provide(s, events.Transport, transport); err != nil || !confirmed {
			return err
		}
		if err := wire.RequireAck(transport); err != nil {
			return err
		}
		return plugin.Provide(s, events.Confirmed, transport)
	}}
}
