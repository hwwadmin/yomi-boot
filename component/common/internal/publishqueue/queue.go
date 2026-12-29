// Package publishqueue 管理消息发布工作池的提交、排空与退出等待。
package publishqueue

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/worker"
	"github.com/hwwadmin/yomi-boot/component/core/appctx"
)

var ErrDrained = errors.New("publisher: queue closed")

type Queue struct {
	pool     worker.WorkerService
	timeout  time.Duration
	mu       sync.Mutex
	direct   sync.WaitGroup
	sealed   bool
	once     sync.Once
	drainErr error
	active   context.Context
	cancel   context.CancelFunc
}

func New(pool worker.WorkerService, timeout time.Duration) *Queue {
	active, cancel := context.WithCancel(context.Background())
	return &Queue{pool: pool, timeout: timeout, active: active, cancel: cancel}
}

// Submit 在入队期间响应调用方取消。接受的任务保留上下文值，发送时独立计时。
func (q *Queue) Submit(ctx context.Context, send func(context.Context) error) error {
	if q == nil {
		return ErrDrained
	}
	q.mu.Lock()
	if q.sealed {
		q.mu.Unlock()
		return ErrDrained
	}
	if q.pool == nil {
		q.direct.Add(1)
	}
	q.mu.Unlock()
	ctx = appctx.OrBackground(ctx)
	if q.pool == nil {
		defer q.direct.Done()
		active, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(q.active, cancel)
		defer stop()
		return send(active)
	}
	return q.pool.SubmitContext(ctx, func(poolCtx context.Context) error {
		active, cancel := context.WithTimeout(context.WithoutCancel(ctx), q.timeout)
		defer cancel()
		if err := poolCtx.Err(); err != nil {
			return err
		}
		stop := context.AfterFunc(poolCtx, cancel)
		defer stop()
		return send(active)
	})
}

func (q *Queue) Drain(ctx context.Context) error {
	if q == nil {
		return nil
	}
	q.once.Do(func() { q.drainErr = q.shutdown(ctx, func(pool worker.WorkerService) error { return pool.Drain(ctx) }) })
	return q.drainErr
}

// Close 在独立使用时采用工作池默认预算。已排空的队列不重复报告排空错误。
func (q *Queue) Close() error {
	if q == nil {
		return nil
	}
	var err error
	q.once.Do(func() {
		err = q.shutdown(context.Background(), worker.WorkerService.Close)
		q.drainErr = err
	})
	return err
}

func (q *Queue) shutdown(ctx context.Context, stopPool func(worker.WorkerService) error) error {
	q.mu.Lock()
	q.sealed = true
	q.mu.Unlock()
	defer q.cancel()
	if q.pool != nil {
		err := stopPool(q.pool)
		q.pool.Wait()
		return err
	}
	stop := context.AfterFunc(ctx, q.cancel)
	defer stop()
	q.direct.Wait()
	return ctx.Err()
}
