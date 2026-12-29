package events

import (
	"github.com/hwwadmin/yomi-boot/component/common/event"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Publisher = plugin.Define[*event.Publisher]("event.publisher")
	Receiver  = plugin.Define[*event.Receiver]("event.receiver")
)
