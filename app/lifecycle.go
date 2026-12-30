package app

import (
	"context"
	"errors"
	"time"
)

// ResourceState 表示运行时对节点的清理结论。Protected 的完整原因见 Snapshot.Blockers。
type ResourceState string

const (
	NotAcquired   ResourceState = "not_acquired"
	Acquiring     ResourceState = "acquiring"
	Acquired      ResourceState = "acquired"
	Protected     ResourceState = "protected"
	Released      ResourceState = "released"
	ReleaseFailed ResourceState = "release_failed"
)

type pendingHook struct {
	phase  string
	result chan error
}

type lifecycle struct {
	// pending 和 drainBusy 由生命周期驱动方依序转交给下一阶段。
	pending   *pendingHook
	drainBusy error
	// 快照、任务和清理分支共享的状态由 Runtime.mu 保护。
	resource ResourceState
	blockers []Blocker
}

func (r *Runtime) setResource(n *node, state ResourceState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// 已超时的 Init 即使迟到返回，也不能撤销保护。
	if n.lifecycle.resource != Protected {
		n.lifecycle.resource = state
	}
}

func (r *Runtime) resource(n *node) ResourceState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return n.lifecycle.resource
}

func (r *Runtime) startHook(ctx context.Context, n *node, phase string, fn func() error) error {
	return r.startResult(n, phase, r.call(ctx, n, phase, fn))
}

func (r *Runtime) startResult(n *node, phase string, err error) error {
	if errors.Is(err, ErrBusy) {
		return r.block(n, phase, err)
	}
	return err
}

// Drain 的占用暂存到 Stop 和任务退出后统一判定。启动占用和任务占用不可撤销。
func (l *lifecycle) drainResult(err error) error {
	if errors.Is(err, ErrBusy) {
		l.drainBusy = err
		return nil
	}
	return err
}

func (r *Runtime) settlePending(ctx context.Context, n *node) error {
	p := n.lifecycle.pending
	if p == nil {
		return nil
	}
	started := time.Now()
	select {
	case err := <-p.result:
		n.lifecycle.pending = nil
		if err == nil || onlyCanceled(err) {
			return nil
		}
		cause := &LifecycleError{ErrPhase, p.phase, n.id, err}
		if p.phase == "drain" {
			return n.lifecycle.drainResult(cause)
		}
		return r.startResult(n, p.phase, cause)
	case <-ctx.Done():
		r.record(n, "stop.pending", started, WaitTimeout, ctx.Err())
		return r.block(n, "stop.pending", ctx.Err())
	}
}

func (r *Runtime) markRecovered(n *node, phase string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.history {
		h := &r.history[i]
		if h.PluginID == n.id && (h.Phase == phase || h.Phase == phase+".late") && h.ErrorCode == ErrBusy.Error() {
			h.Recovered = true
		}
	}
}

// StageTiming 的剩余时间以阶段完成时刻为准，执行中按快照时刻计算。
type StageTiming struct {
	Stage                           State
	StartedAt, FinishedAt, Deadline time.Time
	Elapsed, Remaining              time.Duration
}

type ShutdownStatus struct {
	StartedAt, FinishedAt time.Time
	Elapsed, Remaining    time.Duration
	Stages                []StageTiming
}

// 调用方持有 Runtime.mu。
func (r *Runtime) shutdownStatus(now time.Time) ShutdownStatus {
	if r.stopAt.IsZero() {
		return ShutdownStatus{}
	}
	if !r.finishedAt.IsZero() {
		now = r.finishedAt
	}
	s := ShutdownStatus{StartedAt: r.stopAt, FinishedAt: r.finishedAt, Elapsed: now.Sub(r.stopAt)}
	s.Remaining = max(0, r.opts.ShutdownTimeout-s.Elapsed)
	for _, v := range r.stages {
		end := v.FinishedAt
		if end.IsZero() {
			end = now
		}
		v.Elapsed = end.Sub(v.StartedAt)
		v.Remaining = max(0, v.Deadline.Sub(end))
		s.Stages = append(s.Stages, v)
	}
	return s
}
