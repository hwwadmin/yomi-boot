package events

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/plugin"
)

type Sender interface {
	Publish(context.Context, wire.Event) error
	PublishInTx(context.Context, wire.Event) error
}

var (
	Transport = plugin.Define[wire.Transport]("event.transport")
	Confirmed = plugin.Define[wire.Transport]("event.transport.ack")
	Publisher = plugin.Define[Sender]("event.publisher")
	Receiver  = plugin.Define[wire.Receiver]("event.receiver")
)
