package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hwwadmin/yomi-boot/plugin"
)

// shutdown 以首次停止时刻计算三个共享截止点。各阶段只遍历已进入 Init 的节点。
func (r *Runtime) shutdown() {
	r.mu.Lock()
	end := r.stopAt.Add(r.opts.ShutdownTimeout)
	wasRunning := false
	select {
	case <-r.open:
		wasRunning = true
	default:
	}
	r.mu.Unlock()
	stopEnd := end.Add(-r.opts.CloseReserve)
	if wasRunning {
		r.reverse(Draining, stopEnd.Add(-r.opts.StopReserve), r.drain)
	}
	r.cancel()
	r.reverse(Stopping, stopEnd, r.stop)
	r.reverse(Closing, end, r.release)
}

func (r *Runtime) reverse(state State, end time.Time, fn func(context.Context, *node) error) {
	r.mu.Lock()
	r.state = state
	r.mu.Unlock()
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()
	for i := len(r.nodes) - 1; i >= 0; i-- {
		n := r.nodes[i]
		if err := fn(ctx, n); err != nil {
			r.mu.Lock()
			r.result = errors.Join(r.result, err)
			r.mu.Unlock()
		}
	}
}

func (r *Runtime) drain(ctx context.Context, n *node) error {
	r.mu.Lock()
	idle := n.idle
	r.mu.Unlock()
	if err := waitFor(ctx, idle); err != nil {
		return &LifecycleError{ErrPhase, "drain", n.id, err}
	}
	if d, ok := n.unit.(plugin.Drainer); ok {
		return r.call(ctx, n, "drain", func() error { return d.Drain(ctx) })
	}
	return nil
}

func waitFor(ctx context.Context, ch <-chan struct{}) error {
	if ch == nil {
		return nil
	}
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

func (r *Runtime) stop(ctx context.Context, n *node) error {
	var errs []error
	if n.pending != nil {
		select {
		case err := <-n.pending:
			n.pending = nil
			if err != nil && !errors.Is(err, context.Canceled) {
				errs = append(errs, &LifecycleError{ErrPhase, "cleanup", n.id, err})
			}
		case <-ctx.Done():
			return r.block(n, ctx.Err())
		}
	}
	if n.busy {
		return errors.Join(errs...)
	}
	if s, ok := n.unit.(plugin.Stopper); ok && n.startEntered {
		if err := r.call(ctx, n, "stop", func() error { return s.Stop(ctx) }); err != nil {
			return errors.Join(errors.Join(errs...), r.block(n, err))
		}
	}
	r.mu.Lock()
	joined, idle := n.joined, n.idle
	r.mu.Unlock()
	if err := waitFor(ctx, joined); err != nil {
		errs = append(errs, r.block(n, err))
	} else if err := waitFor(ctx, idle); err != nil {
		errs = append(errs, r.block(n, err))
	}
	return errors.Join(errs...)
}

func (r *Runtime) release(ctx context.Context, n *node) error {
	if n.busy || !n.entered {
		return nil
	}
	if ctx.Err() != nil {
		return r.block(n, ctx.Err())
	}
	err := r.call(ctx, n, "close", func() error { return n.unit.Close(ctx) })
	if n.pending != nil {
		return r.block(n, err)
	}
	return err
}

// 未证实退出的节点及其全部依赖必须继续存活。无关分支仍可清理。
func (r *Runtime) block(n *node, cause error) error {
	blocked := map[*entry]bool{n.entry: true}
	var names []string
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.nodes) - 1; i >= 0; i-- {
		other := r.nodes[i]
		if !blocked[other.entry] {
			continue
		}
		other.busy = true
		names = append(names, other.id)
		for _, d := range other.deps {
			blocked[d] = true
		}
	}
	return &LifecycleError{ErrBusy, "shutdown", n.id, fmt.Errorf("%v: %w", names, cause)}
}
