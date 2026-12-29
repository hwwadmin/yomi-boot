// Package worker 基于 ants 协程池的工作池实现，支持阻塞/非阻塞提交、超时控制与优雅停机
//
// @author zwei
package worker

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"

	"github.com/panjf2000/ants/v2"
)

var _ WorkerService = (*antsWorker)(nil)

const antsBackend = "ants"

// antsStatus ants 工作池状态
type antsStatus int

const (
	antsStatusInit    antsStatus = iota // 初始化
	antsStatusRunning                   // 启动
	antsStatusClosed                    // 关闭
)

// antsWorker 基于 ants goroutine 池的工作池
type antsWorker struct {
	status     antsStatus
	mu         sync.Mutex
	stopOnce   sync.Once
	stopSubmit chan struct{}
	stopErr    error
	stopDone   chan struct{}
	submitWg   sync.WaitGroup
	taskWg     sync.WaitGroup
	slots      chan struct{} // 已获执行资格的任务，上限 WorkNum
	waiting    chan struct{} // 阻塞等待执行资格的调用，上限 Size
	cfg        WorkConfig
	parentCtx  context.Context
	ctx        context.Context
	cancel     context.CancelFunc
	pool       *ants.Pool
}

// newAntsWorker 创建 ants 工作池
func newAntsWorker(cfg WorkConfig, parentCtx context.Context) (*antsWorker, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	parentCtx = appctx.OrBackground(parentCtx)

	ctx, cancel := context.WithCancel(parentCtx)
	w := &antsWorker{
		status:     antsStatusInit,
		stopDone:   make(chan struct{}),
		stopSubmit: make(chan struct{}),
		slots:      make(chan struct{}, cfg.WorkNum),
		waiting:    make(chan struct{}, cfg.Size),
		cfg:        cfg,
		parentCtx:  parentCtx,
		ctx:        ctx,
		cancel:     cancel,
	}

	// 并发和排队均由外层控制，ants 只负责复用协程。避免在拿到执行资格后
	// 因上一批协程还未归还池子而二次阻塞或误报满载。
	pool, err := ants.NewPool(-1, ants.WithNonblocking(true))
	if err != nil {
		cancel()
		return nil, errors.Wrap(err, "创建 ants 工作池失败")
	}
	w.pool = pool

	return w, nil
}

// Start 启动工作池并监听 parentCtx 自动停机
func (w *antsWorker) Start() {
	w.mu.Lock()
	if w.status != antsStatusInit {
		w.mu.Unlock()
		return
	}
	w.status = antsStatusRunning
	w.mu.Unlock()

	if w.parentCtx.Done() != nil {
		go w.watchParentCtx()
	}

	logger.Info(w.ctx, fmt.Sprintf("worker.%s.start", w.cfg.Name), "backend", antsBackend)
}

// Submit 提交任务到工作池
func (w *antsWorker) Submit(handler WorkerHandler) error {
	return w.SubmitContext(context.Background(), handler)
}

// SubmitContext 提交任务并在入队阶段响应 ctx 取消与入队超时
func (w *antsWorker) SubmitContext(ctx context.Context, handler WorkerHandler) error {
	return w.submit(ctx, handler, true)
}

// TrySubmit 尝试提交任务，队列满时立即返回错误
func (w *antsWorker) TrySubmit(handler WorkerHandler) error {
	return w.submit(w.ctx, handler, false)
}

// Pending 返回 ants 池中阻塞等待 worker 的 Submit 调用数
func (w *antsWorker) Pending() int {
	return len(w.waiting)
}

// Close 停止接收新任务并等待运行中任务结束
func (w *antsWorker) Close() error {
	w.cancel()
	return w.Drain(context.Background())
}

// Wait 阻塞直至工作池停机完成
func (w *antsWorker) Wait() {
	<-w.stopDone
}

// submit 提交任务；block 为 false 时 worker 已满则立即返回 queue_full（与 channel TrySubmit 对齐）
func (w *antsWorker) submit(ctx context.Context, handler WorkerHandler, block bool) error {
	if handler == nil {
		return errors.New("worker.handler 不能为空")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	w.mu.Lock()
	if w.status != antsStatusRunning {
		w.mu.Unlock()
		return errors.Newf("worker.%s.not_run", w.cfg.Name)
	}
	w.submitWg.Add(1)
	w.mu.Unlock()
	defer w.submitWg.Done()

	if err := w.acquire(ctx, block); err != nil {
		return err
	}
	// 等待结束时取消与可执行可能同时发生，提交前再检查一次。
	if err := ctx.Err(); err != nil {
		<-w.slots
		return err
	}
	if w.ctx.Err() != nil {
		<-w.slots
		return errors.Newf("worker.%s.stopped", w.cfg.Name)
	}

	w.taskWg.Add(1)
	err := w.pool.Submit(func() {
		defer w.finishTask()
		runAntsHandler(w.ctx, w.cfg.Name, 0, handler)
	})
	if err != nil {
		w.finishTask()
	}
	return err
}

func (w *antsWorker) finishTask() {
	<-w.slots
	w.taskWg.Done()
}

// acquire 直接在提交者所在协程等待，超时或取消后不会在 ants 内留下排队任务。
func (w *antsWorker) acquire(ctx context.Context, block bool) error {
	select {
	case w.slots <- struct{}{}:
		return nil
	default:
	}
	if !block {
		return errors.Newf("worker.%s.queue_full", w.cfg.Name)
	}
	select {
	case w.waiting <- struct{}{}:
		defer func() { <-w.waiting }()
	default:
		return errors.Newf("worker.%s.queue_full", w.cfg.Name)
	}

	timer := time.NewTimer(w.cfg.effectiveSubmitTimeout())
	defer timer.Stop()
	select {
	case w.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-w.stopSubmit:
		return errors.Newf("worker.%s.stopped", w.cfg.Name)
	case <-timer.C:
		return errors.Newf("worker.%s.submit_timeout", w.cfg.Name)
	}
}

func (w *antsWorker) Drain(ctx context.Context) error {
	w.stopOnce.Do(func() {
		defer close(w.stopDone)

		w.mu.Lock()
		if w.status == antsStatusClosed {
			w.mu.Unlock()
			return
		}
		w.status = antsStatusClosed
		w.mu.Unlock()

		close(w.stopSubmit)
		stop := context.AfterFunc(ctx, w.cancel)
		w.submitWg.Wait() // 此后不会再增加 taskWg
		w.taskWg.Wait()
		stop()
		w.stopErr = ctx.Err()
		w.cancel()
		if w.pool != nil {
			w.pool.Release()
		}

		logger.Info(w.ctx, fmt.Sprintf("worker.%s.stop", w.cfg.Name), "backend", antsBackend)
	})
	return w.stopErr
}

// watchParentCtx 监听 parentCtx 取消并触发自动停机
func (w *antsWorker) watchParentCtx() {
	defer func() {
		if r := recover(); r != nil {
			logger.Warn(w.ctx, fmt.Sprintf("worker.%s.watch_parent_ctx.panic", w.cfg.Name), "panic", r)
		}
	}()
	select {
	case <-w.parentCtx.Done():
		_ = w.Close()
	case <-w.stopDone:
	}
}

// runAntsHandler 执行任务并统一处理 panic 与 error 日志
func runAntsHandler(ctx context.Context, name string, workerIndex int, handler WorkerHandler) {
	defer func() {
		if r := recover(); r != nil {
			logger.Warn(ctx, fmt.Sprintf("worker.%s.%d.job.panic", name, workerIndex), "panic", r)
		}
	}()
	if err := handler(ctx); err != nil {
		logErr := errors.Wrap(err, "worker.%s.%d job error", name, workerIndex)
		logger.Warn(ctx, fmt.Sprintf("worker.%s.%d.error", name, workerIndex), "error", logErr)
	}
}
