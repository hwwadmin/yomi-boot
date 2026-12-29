// Package streamadapter Fail Fast 消费端点
//
// @author zwei
package streamadapter

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
)

// MustStartRedisStreamRecordConsumer 启动 HTTP 访问记录 Redis Stream 消费者，失败时 log + panic
func MustStartRedisStreamRecordConsumer(
	parentCtx context.Context,
	consumer redisstream.ConsumerService,
	id string,
	cfg RedisStreamRecordConsumerConfig,
	handler accesslog.Handler,
) {
	if err := StartRedisStreamRecordConsumer(parentCtx, consumer, id, cfg, handler); err != nil {
		logger.ErrorWithoutCtx("HTTP 访问记录 Redis Stream 消费者启动失败", "error", err)
		panic(err)
	}
}
