// Package httprecord 提供 HTTP 访问记录采集与处理能力
//
// @author zwei
package httprecord

import (
	"context"
	"sync"

	"github.com/hwwadmin/yomi-boot/component/core/accesslog"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
)

// MemoryRecordConsumerConfig 表示 HTTP 访问记录内存消费者参数
type MemoryRecordConsumerConfig struct {
	Ready   <-chan struct{} // 非空时等到应用就绪才允许消费
	Workers int             // Workers 是消费协程数
}

// StartMemoryRecordConsumer 启动 HTTP 访问记录内存队列消费者
// 业务 handler 返回 Retry 时记 Warn 后丢弃（内存队列无可靠重投）
func StartMemoryRecordConsumer(
	parentCtx context.Context,
	svc *MemoryHttpRecordService,
	cfg MemoryRecordConsumerConfig,
	handler accesslog.Handler,
) error {
	if svc == nil {
		return errors.New("HTTP 访问记录内存服务未初始化")
	}
	if handler == nil {
		return errors.New("HTTP 访问记录消费处理函数不能为空")
	}
	if cfg.Workers <= 0 {
		return errors.New("HTTP 访问记录内存消费协程数必须大于 0")
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	svc.consumerMu.Lock()
	defer svc.consumerMu.Unlock()
	if err := parentCtx.Err(); err != nil {
		return err
	}
	if svc.sealed || svc.ctx == nil || svc.ctx.Err() != nil {
		return errors.New("HTTP 访问记录内存服务未启动或已关闭")
	}
	if svc.consumerCancel != nil {
		return errors.New("HTTP 访问记录内存消费者已启动")
	}

	runCtx, cancel := context.WithCancel(parentCtx)
	svc.consumerCancel = cancel
	done := make(chan struct{})
	svc.consumerDone = done

	var wg sync.WaitGroup
	for i := 0; i < cfg.Workers; i++ {
		wg.Add(1)
		go func(workerIndex int) {
			defer wg.Done()
			if cfg.Ready != nil {
				select {
				case <-cfg.Ready:
				case <-runCtx.Done():
					return
				case <-svc.ctx.Done():
					return
				}
			}
			runMemoryRecordWorker(runCtx, svc, workerIndex, handler)
		}(i)
	}

	go func() {
		wg.Wait()
		cancel()
		// 旧消费者全部退出后才允许新一轮启动。
		svc.consumerMu.Lock()
		svc.consumerCancel = nil
		close(done)
		svc.consumerMu.Unlock()
	}()

	return nil
}

// runMemoryRecordWorker 从内存队列拉取记录并委托业务 handler
// Drain 关闭写端后读完队列。强制取消则尽快退出。
func runMemoryRecordWorker(
	ctx context.Context,
	svc *MemoryHttpRecordService,
	workerIndex int,
	handler accesslog.Handler,
) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-svc.ctx.Done():
			return
		default:
		}

		select {
		case <-ctx.Done():
			return
		case <-svc.ctx.Done():
			return
		case record, ok := <-svc.queue:
			if !ok {
				return
			}
			if record == nil {
				continue
			}
			svc.consumerMu.Lock()
			if svc.ctx.Err() != nil {
				svc.consumerMu.Unlock()
				return
			}
			svc.stats.Pending--
			svc.stats.Processing++
			svc.consumerMu.Unlock()

			success := invokeMemoryRecordHandler(ctx, workerIndex, record, handler)

			svc.consumerMu.Lock()
			svc.stats.Processing--
			if success {
				svc.stats.Succeeded++
			} else {
				svc.stats.Failed++
			}
			svc.consumerMu.Unlock()
		}
	}
}

// invokeMemoryRecordHandler 调用业务 handler 并统一处理 panic / Retry
func invokeMemoryRecordHandler(
	ctx context.Context,
	workerIndex int,
	record *accesslog.Record,
	handler accesslog.Handler,
) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			logger.Warn(ctx, "HTTP 访问记录内存消费 panic",
				"panic", r,
				"worker", workerIndex,
				traceid.Traceparent, record.TraceParent,
				"path", record.Path,
			)
		}
	}()

	result := handler(ctx, record)
	if result.Status == accesslog.Retry {
		logger.Warn(ctx, "HTTP 访问记录内存消费返回 Retry，已丢弃",
			"worker", workerIndex,
			traceid.Traceparent, record.TraceParent,
			"path", record.Path,
			"method", record.Method,
		)
	}
	return result.Status == accesslog.OK
}
