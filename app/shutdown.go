package app

import (
	"context"
	"errors"
	"slices"
	"time"
)

// 启动回滚不排空。所有截止时间均从首次停机信号计算，避免逐个组件累加超时。
func (r *Runtime) shutdown(at time.Time) error {
	base := r.meter.Bind(context.Background())
	var result error
	select {
	case <-r.open:
		ctx, cancel := context.WithDeadline(base, at.Add(r.opts.ShutdownTimeout/2))
		result = r.drain(ctx)
		cancel()
	default:
	}

	r.cancelActive()
	stop, cancel := context.WithDeadline(base, at.Add(r.opts.stopBudget()))
	result = errors.Join(result, r.stop(stop))
	cancel()

	end, cancel := context.WithDeadline(base, at.Add(r.opts.ShutdownTimeout))
	defer cancel()
	return errors.Join(result, r.release(end))
}

// 所有生产者交还在途计数后才能封口。消费者可能等封口才能结束，不能提前等 joined。
func (r *Runtime) drain(ctx context.Context) error {
	if r.protected() {
		return nil
	}
	if err := waitFor(ctx, r.idle); err != nil {
		return &LifecycleError{ErrPhase, "drain.idle", "app", err}
	}
	var result error
	for _, n := range slices.Backward(r.resources) {
		if r.protected() || r.pending != nil {
			break
		}
		if n.hooks.Drain != nil {
			result = errors.Join(result, r.call(ctx, n, "drain", n.hooks.Drain))
		}
	}
	return result
}

// 先通知所有组件停止再等任务。即使资源已受保护，也要等待在途工作并汇总收尾错误。
func (r *Runtime) stop(ctx context.Context) error {
	result := r.settlePending(ctx)
	for _, n := range slices.Backward(r.resources) {
		if r.protected() {
			break
		}
		if n.hooks.Stop != nil {
			result = errors.Join(result, r.call(ctx, n, "stop", n.hooks.Stop))
		}
	}
	taskErr := waitFor(ctx, r.joined)
	idleErr := waitFor(ctx, r.idle)
	if taskErr == nil && idleErr == nil {
		return result
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	// 超时和任务退出可能同时发生。即使取锁时计数已经归零，也不能丢掉超时结论。
	if taskErr != nil && r.tasks == 0 {
		result = errors.Join(result, r.blockLocked("app", "stop.tasks", taskErr))
	}
	if idleErr != nil && r.inflight == 0 {
		result = errors.Join(result, r.blockLocked("app", "stop.idle", idleErr))
	}
	for _, n := range r.resources {
		if n.tasks > 0 {
			result = errors.Join(result, r.blockLocked(n.id, "stop.tasks", taskErr))
		}
		if n.inflight > 0 {
			result = errors.Join(result, r.blockLocked(n.id, "stop.idle", idleErr))
		}
	}
	return result
}

// 已完成的普通关闭错误继续汇总。退出结果不明时，保留全部尚未释放的资源。
func (r *Runtime) release(ctx context.Context) error {
	var result error
	for _, n := range slices.Backward(r.resources) {
		if r.protected() {
			break
		}
		var err error
		if n.hooks.Close != nil {
			err = r.call(ctx, n, "close", n.hooks.Close)
			result = errors.Join(result, err)
			if errors.Is(err, ErrBusy) {
				break
			}
		}
		r.mu.Lock()
		if err != nil {
			n.status = ReleaseFailed
		} else {
			n.status = Released
		}
		r.mu.Unlock()
	}
	return result
}

// 已完成的等待优先于调用方取消。
func waitFor(ctx context.Context, ch <-chan struct{}) error {
	select {
	case <-ch:
		return nil
	default:
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
