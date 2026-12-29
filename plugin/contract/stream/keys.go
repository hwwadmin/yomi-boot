package stream

import (
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Publish   = plugin.Define[redisstream.PublisherService]("stream.publish")
	Consumers = plugin.Define[redisstream.Subscriptions]("stream.subscriptions")
)
