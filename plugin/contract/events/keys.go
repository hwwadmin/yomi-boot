package events

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/plugin"
)

type Sender interface {
	Publish(context.Context, wire.Event) error
	PublishInTx(context.Context, wire.Event) error
}
type Consumer interface {
	WrapHandler(func(context.Context, wire.Event) error) kafka.ConsumeHandler
}

var (
	Publisher = plugin.Define[Sender]("event.publisher")
	Receiver  = plugin.Define[Consumer]("event.receiver")
)
