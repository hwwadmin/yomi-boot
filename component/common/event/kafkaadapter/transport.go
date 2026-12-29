package kafkaadapter

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
)

// Transport 借用 Kafka 发送端。事件 ID 是分区键，生命周期归原发布插件所有。
type Transport struct{ Sender kafka.Sender }

func (t Transport) WaitsForAck() bool { return kafka.RequireBrokerAck(t.Sender) == nil }

func (t Transport) Send(ctx context.Context, evt wire.Event) error {
	if err := wire.RequireAck(t); err != nil {
		return err
	}
	return t.Sender.PublishJSON(ctx, evt.Topic, evt.EventID, evt)
}
