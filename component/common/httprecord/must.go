// Package httprecord Fail Fast 消费端点
//
// @author zwei
package httprecord

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
)

// MustStartMemoryRecordConsumer 启动 HTTP 访问记录内存队列消费者，失败时 log + panic
func MustStartMemoryRecordConsumer(
	parentCtx context.Context,
	svc *MemoryHttpRecordService,
	cfg MemoryRecordConsumerConfig,
	handler accesslog.Handler,
) {
	if err := StartMemoryRecordConsumer(parentCtx, svc, cfg, handler); err != nil {
		logger.ErrorWithoutCtx("HTTP 访问记录内存消费者启动失败", "error", err)
		panic(err)
	}
}
