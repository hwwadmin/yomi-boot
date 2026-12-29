// Package event 提供普通消息事件消费能力
//
// @author zwei
package event

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
)

// NormalReceiver 普通消息事件接收器，允许重复消费与消息丢失
type NormalReceiver struct{}

// NewNormalReceiver 创建普通消息事件接收器
func NewNormalReceiver() *NormalReceiver {
	return &NormalReceiver{}
}

// Receive 对普通消息只执行一次。业务错误记录后确认。
func (r *NormalReceiver) Receive(ctx context.Context, msg wire.Delivery, fn wire.Handler) wire.Outcome {
	if fn == nil {
		logger.Warn(ctx, "[消息队列事件]action 未配置")
		return wire.Drop
	}
	if len(msg.Value) == 0 {
		logger.Warn(ctx, "[消息队列事件]消息为空，已被抛弃")
		return wire.Drop
	}

	evt, ok := ParseAndValidate(msg.Value, false)
	if !ok {
		return wire.Drop
	}
	if evt.EventID != "" {
		logger.Warn(ctx, "[消息队列事件]NormalReceiver 检测到带 eventId 的事件，如需业务幂等保障请改用 Receiver",
			"eventId", evt.EventID, "topic", evt.Topic)
	}

	// 普通消费的 panic 和返回错误遵循同一确认策略，避免触发上游重试。
	if err := invokeEventHandler(fn, ctx, evt); err != nil {
		logger.Error(ctx, "[消息队列事件]消费异常", "message", string(msg.Value), "error", err)
	}
	return wire.Ack
}
