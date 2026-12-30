package app

import (
	"context"
	"errors"
)

type pendingHook struct {
	resource, phase string
	result          <-chan error
}

func (r *Runtime) protected() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.blockers) != 0
}

func (r *Runtime) block(id, phase string, cause error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.blockLocked(id, phase, cause)
}

func (r *Runtime) blockLocked(id, phase string, cause error) error {
	r.recordBlockerLocked(id, phase, cause)
	return &LifecycleError{ErrBusy, phase, id, cause}
}

// 外部停机请求和构造失败已有返回错误，只记录保护原因，避免重复包装。
func (r *Runtime) recordBlockerLocked(id, phase string, cause error) {
	r.blockers = append(r.blockers, Blocker{Resource: id, Phase: phase, Reason: errorCode(cause)})
}

// 回调不一定响应取消。即使 Run 已经返回，迟到的发送也不会阻塞或改写终态。
func async(fn func() error) <-chan error {
	result := make(chan error, 1)
	go func() { result <- protect(fn) }()
	return result
}

func (r *Runtime) call(ctx context.Context, n *resource, phase string, fn func(context.Context) error) error {
	// Start 和 Drain 可在 Stop 前等到回调返回，Stop 和 Close 超时须立即保护资源。
	canSettle := phase == "start" || phase == "drain"
	err := ctx.Err()
	if err == nil {
		result := async(func() error { return fn(n.bind(ctx)) })
		select {
		case err = <-result:
		case <-ctx.Done():
			if canSettle {
				r.pending = &pendingHook{n.id, phase, result}
			}
			err = ctx.Err()
		}
	}
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrBusy) || (!canSettle && uncertain(ctx, err)) {
		return r.block(n.id, phase, err)
	}
	code := ErrPhase
	if errors.Is(err, ErrContract) {
		code = ErrContract
	}
	return &LifecycleError{code, phase, n.id, err}
}

// Start 或 Drain 中断后，必须在调用 Stop 前确认上一回调已退出。
func (r *Runtime) settlePending(ctx context.Context) error {
	p := r.pending
	if p == nil {
		return nil
	}
	r.pending = nil
	select {
	case err := <-p.result:
		if err == nil || onlyCanceled(err) {
			return nil
		}
		if errors.Is(err, ErrBusy) {
			return r.block(p.resource, p.phase, err)
		}
		return &LifecycleError{ErrPhase, p.phase, p.resource, err}
	case <-ctx.Done():
		return r.block(p.resource, "stop.pending", ctx.Err())
	}
}
