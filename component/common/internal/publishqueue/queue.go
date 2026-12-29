// Package publishqueue 管理消息发布工作池的提交、排空与退出等待。
package publishqueue

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/worker"
	"github.com/hwwadmin/yomi-boot/component/core/appctx"
)

var ErrDrained = errors.New("publisher: queue closed")

type Queue struct {
	pool    worker.WorkerService
	timeout time.Duration
	direct  sync.RWMutex // 未配置工作池时等待同步发送退出。
	sealed  atomic.Bool
	drain   func() error
}

func New(pool worker.WorkerService, timeout time.Duration) *Queue {
	q := &Queue{pool: pool, timeout: timeout}
	q.drain = sync.OnceValue(func() error {
		q.sealed.Store(true)
		if pool == nil {
			q.direct.Lock()
			defer q.direct.Unlock()
			return nil
		}
		err := pool.Close()
		pool.Wait()
		return err
	})
	return q
}

// Submit 在入队期间响应调用方取消。接受的任务保留上下文值，发送时独立计时。
func (q *Queue) Submit(ctx context.Context, send func(context.Context) error) error {
	if q == nil || q.sealed.Load() {
		return ErrDrained
	}
	ctx = appctx.OrBackground(ctx)
	if q.pool == nil {
		q.direct.RLock()
		defer q.direct.RUnlock()
		if q.sealed.Load() {
			return ErrDrained
		}
		return send(ctx)
	}
	return q.pool.SubmitContext(ctx, func(context.Context) error {
		active, cancel := context.WithTimeout(context.WithoutCancel(ctx), q.timeout)
		defer cancel()
		return send(active)
	})
}

func (q *Queue) Drain() error {
	if q == nil {
		return nil
	}
	return q.drain()
}
