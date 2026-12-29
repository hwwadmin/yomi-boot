// Package redisstream 提供 Redis Stream 异步发布能力
//
// @author zwei
package redisstream

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/internal/publishqueue"
	"github.com/hwwadmin/yomi-boot/component/common/worker"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

var _ PublisherService = (*asyncPublisher)(nil)

// asyncPublisher 通过工作池异步调度底层同步发布。
// 入队失败（队列满、等待超时、工作池未启动或已停止）直接返回错误，不改为同步发送。
// 未提供工作池时，异步方法用调用方 ctx 当场发送。
type asyncPublisher struct {
	sync  PublisherService
	queue *publishqueue.Queue
}

// NewAsyncPublisher 创建带异步发送能力的 Redis Stream 发布者装饰器
func NewAsyncPublisher(sync PublisherService, publishWorker worker.WorkerService, sendTimeout time.Duration) ManagedPublisher {
	if sendTimeout <= 0 {
		sendTimeout = defaultPublishSendTimeout
	}
	return &asyncPublisher{
		sync:  sync,
		queue: publishqueue.New(publishWorker, sendTimeout),
	}
}

// Add 向指定 stream 追加一条消息
func (p *asyncPublisher) Add(ctx context.Context, stream string, values map[string]string) (string, error) {
	return p.sync.Add(ctx, stream, values)
}

// AddBytes 将 payload 写入默认字段后追加
func (p *asyncPublisher) AddBytes(ctx context.Context, stream string, payload []byte) (string, error) {
	return p.sync.AddBytes(ctx, stream, payload)
}

// AddJSON 将对象序列化为 JSON 后写入默认字段并追加
func (p *asyncPublisher) AddJSON(ctx context.Context, stream string, value any) (string, error) {
	return p.sync.AddJSON(ctx, stream, value)
}

// AddAsync 异步入队发布。成功表示任务已进入工作池，不代表 Redis 已确认。入队失败直接返回错误。
func (p *asyncPublisher) AddAsync(ctx context.Context, stream string, values map[string]string) error {
	stream = strings.TrimSpace(stream)
	if stream == "" {
		return errors.New("redisstream: stream 不能为空")
	}
	if len(values) == 0 {
		return errors.New("redisstream: values 不能为空")
	}
	clonedStream := stream
	clonedValues := cloneStringMap(values)
	return p.queue.Submit(ctx, func(sendCtx context.Context) error {
		_, err := p.sync.Add(sendCtx, clonedStream, clonedValues)
		return err
	})
}

// AddBytesAsync 异步入队字节载荷发布；入队失败直接返回错误
func (p *asyncPublisher) AddBytesAsync(ctx context.Context, stream string, payload []byte) error {
	if payload == nil {
		return errors.New("redisstream: payload 不能为 nil")
	}
	return p.AddAsync(ctx, stream, map[string]string{PayloadField: string(payload)})
}

// AddJSONAsync 序列化 JSON 后异步入队发布；入队失败直接返回错误
func (p *asyncPublisher) AddJSONAsync(ctx context.Context, stream string, value any) error {
	if value == nil {
		return errors.New("redisstream: value 不能为 nil")
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return errors.Wrap(err, "序列化 Redis Stream 消息失败")
	}
	return p.AddBytesAsync(ctx, stream, payload)
}

func (p *asyncPublisher) Drain(ctx context.Context) error { return p.queue.Drain(ctx) }

func (p *asyncPublisher) Close() error {
	err := p.queue.Close()
	if p.sync != nil {
		return errors.Join(err, p.sync.Close())
	}
	return err
}

// cloneStringMap 拷贝字符串 map，避免异步执行时与调用方共享底层数据
func cloneStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]string, len(values))
	for k, v := range values {
		out[k] = v
	}
	return out
}
