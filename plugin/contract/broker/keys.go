package broker

import (
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Publish   = plugin.Define[kafka.Sender]("kafka.publish")
	Confirmed = plugin.Define[kafka.Sender]("kafka.publish.ack")
	Consumers = plugin.Define[kafka.Subscriptions]("kafka.subscriptions")
)
