// Package redisstream 组件装配
//
// @author zwei
package redisstream

import (
	"context"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/worker"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"

	redisv9 "github.com/redis/go-redis/v9"
)

// Components 聚合 Redis Stream 发布者与消费者管理器
type Components struct {
	Publisher ManagedPublisher // Publisher 是消息发布者
	Consumer  *ConsumerManager // Consumer 是消费者管理器
}

// NewComponents 基于已有 Redis 客户端创建组件；不关闭 client
func NewComponents(ctx context.Context, cfg Config, client *redisv9.Client) (*Components, error) {
	pub, err := NewManagedPublisher(ctx, cfg, client)
	if err != nil {
		return nil, err
	}
	return &Components{Publisher: pub, Consumer: NewConsumerManager(client, toRuntimeConfig(cfg))}, nil
}

// NewSubscriptions 只创建消费者，不为纯消费进程分配发布工作池。
func NewSubscriptions(cfg Config, client *redisv9.Client) (*ConsumerManager, error) {
	if client == nil {
		return nil, errors.New("redisstream: Redis client 不能为 nil")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return NewConsumerManager(client, toRuntimeConfig(cfg)), nil
}

// NewManagedPublisher 仅拥有发布工作池，底层连接由调用方管理。
func NewManagedPublisher(ctx context.Context, cfg Config, client *redisv9.Client) (ManagedPublisher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("redisstream: Redis client 不能为 nil")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	runtime := toRuntimeConfig(cfg)
	syncPublisher := NewPublisher(client, runtime)

	publishWorkerCfg := buildPublishWorkerConfig(cfg.PublishWorker)
	publishWorker, err := worker.NewWorker(publishWorkerCfg, context.WithoutCancel(ctx))
	if err != nil {
		_ = syncPublisher.Close()
		return nil, err
	}
	publishWorker.Start()

	if runtime.KeyPrefix != "" && !strings.HasSuffix(runtime.KeyPrefix, ":") {
		logger.Warn(ctx, "key_prefix 建议以 ':' 结尾，否则会与 stream 名直接粘连", "key_prefix", runtime.KeyPrefix)
	}
	logger.Info(ctx,
		"初始化 Redis Stream 发布者成功",
		"key_prefix", runtime.KeyPrefix,
		"default_maxlen", runtime.DefaultMaxLen,
		"block_ms", runtime.Block.Milliseconds(),
		"count", runtime.Count,
		"publish_worker_num", publishWorkerCfg.WorkNum,
		"publish_worker_size", publishWorkerCfg.Size,
		"publish_send_timeout_ms", cfg.PublishWorker.SendTimeout().Milliseconds(),
	)

	return NewAsyncPublisher(syncPublisher, publishWorker, cfg.PublishWorker.SendTimeout()), nil
}

// buildPublishWorkerConfig 将 Redis Stream 异步发布工作池配置转换为 worker 配置
func buildPublishWorkerConfig(cfg PublishWorkerConfig) worker.WorkConfig {
	workNum := cfg.WorkNum
	if workNum <= 0 {
		workNum = defaultPublishWorkerNum
	}
	size := cfg.Size
	if size <= 0 {
		size = defaultPublishWorkerSize
	}
	workCfg := worker.WorkConfig{
		Name:    "redisstream.publish",
		WorkNum: workNum,
		Size:    size,
	}
	if cfg.SubmitTimeoutSeconds > 0 {
		workCfg.SubmitTimeout = time.Duration(cfg.SubmitTimeoutSeconds) * time.Second
	}
	return workCfg
}

// Close 停止消费者并关闭发布者；不关闭底层 Redis client
func (c *Components) Close() error {
	if c == nil {
		return nil
	}
	var joined error
	if c.Consumer != nil {
		joined = errors.Join(joined, c.Consumer.Close())
	}
	if c.Publisher != nil {
		joined = errors.Join(joined, c.Publisher.Close())
	}
	return joined
}

// toRuntimeConfig 将配置转换为运行时默认参数
func toRuntimeConfig(cfg Config) RuntimeConfig {
	return RuntimeConfig{
		KeyPrefix:     cfg.KeyPrefixOrDefault(),
		DefaultMaxLen: cfg.DefaultMaxLenOrDefault(),
		Block:         cfg.Block(),
		Count:         cfg.CountOrDefault(),
		ClaimMinIdle:  cfg.ClaimMinIdle(),
		ClaimInterval: cfg.ClaimInterval(),
		StopTimeout:   cfg.StopTimeout(),
	}
}
