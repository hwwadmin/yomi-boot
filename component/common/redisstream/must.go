// Package redisstream Fail Fast 初始化
//
// @author zwei
package redisstream

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/core/logger"

	redisv9 "github.com/redis/go-redis/v9"
)

// MustNewComponents 校验配置并创建组件，失败时 log + panic
func MustNewComponents(ctx context.Context, cfg Config, client *redisv9.Client) *Components {
	components, err := NewComponents(ctx, cfg, client)
	if err != nil {
		logger.Error(ctx, "redisstream 初始化失败", "error", err)
		panic(err)
	}
	return components
}
