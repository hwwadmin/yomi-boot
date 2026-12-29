// Package recordwire 提供 HTTP 访问记录采集与处理能力
//
// @author zwei
package recordwire

import (
	"context"
	"time"
)

// PublishBudget 是访问记录投递的独立预算：发布队列满时最多等待该时长，
// 超时直接丢弃，避免把发布背压传给业务请求
const PublishBudget = 200 * time.Millisecond

// PublishContext 返回记录投递使用的短预算上下文；不随请求取消而放弃，
// 但最多等待 PublishBudget
func PublishContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), PublishBudget)
}
