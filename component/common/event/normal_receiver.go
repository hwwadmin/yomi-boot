// Package event 提供普通消息事件消费能力
//
// @author zwei
package event

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/core/logger"

	yomikafka "github.com/hwwadmin/yomi-boot/component/common/kafka"
)

// NormalReceiver 普通消息事件接收器，允许重复消费与消息丢失
type NormalReceiver struct{}

// NewNormalReceiver 创建普通消息事件接收器
func NewNormalReceiver() *NormalReceiver {
	return &NormalReceiver{}
}

// WrapHandler 将业务处理函数包装为 Kafka 消费 handler，最终总会 ack
func (r *NormalReceiver) WrapHandler(fn func(ctx context.Context, evt Event) error) yomikafka.ConsumeHandler {
	if fn == nil {
		return func(ctx context.Context, msg yomikafka.Message) yomikafka.ConsumeResult {
			logger.Warn(ctx, "[消息队列事件]action 未配置")
			return yomikafka.AckDrop()
		}
	}

	return func(ctx context.Context, msg yomikafka.Message) yomikafka.ConsumeResult {
		if len(msg.Value) == 0 {
			logger.Warn(ctx, "[消息队列事件]消息为空，已被抛弃")
			return yomikafka.AckDrop()
		}

		evt, ok := ParseAndValidate(msg.Value, false)
		if !ok {
			return yomikafka.AckDrop()
		}
		if evt.EventID != "" {
			logger.Warn(ctx, "[消息队列事件]NormalReceiver 检测到带 eventId 的事件，如需业务幂等保障请改用 Receiver",
				"eventId", evt.EventID, "topic", evt.Topic)
		}

		// 普通消费的 panic 和返回错误遵循同一确认策略，避免落入 Kafka 通用重试。
		if err := invokeEventHandler(fn, ctx, evt); err != nil {
			logger.Error(ctx, "[消息队列事件]消费异常", "message", string(msg.Value), "error", err)
		}
		return yomikafka.AckOK()
	}
}
