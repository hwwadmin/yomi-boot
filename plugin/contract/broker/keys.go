package broker

import (
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Publish   = plugin.Define[kafka.PublisherService]("kafka.publish")
	Confirmed = plugin.Define[kafka.PublisherService]("kafka.publish.ack")
	Consumers = plugin.Define[kafka.Subscriptions]("kafka.subscriptions")
)
