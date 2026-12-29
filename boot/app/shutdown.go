package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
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
	ctx, cancel := context.WithDeadline(r.meter.Bind(context.Background()), end)
	defer cancel()
	// 每个节点只等自己的直接下游，互不依赖的分支共享截止点、并行清理。
	waits := make(map[*entry][]<-chan struct{})
	signals := make(map[*entry]chan struct{}, len(r.nodes))
	for _, n := range r.nodes {
		done := make(chan struct{})
		signals[n.entry] = done
		deps := n.resources
		if state == Closing {
			deps = n.releaseDeps
		}
		for _, dep := range deps {
			waits[dep] = append(waits[dep], done)
		}
	}
	results := make([]error, len(r.nodes))
	var group sync.WaitGroup
	for i := len(r.nodes) - 1; i >= 0; i-- {
		n := r.nodes[i]
		group.Go(func() {
			defer close(signals[n.entry])
			for _, ch := range waits[n.entry] {
				<-ch
			}
			results[len(results)-1-i] = fn(ctx, n)
		})
	}
	group.Wait()
	r.mu.Lock()
	for _, err := range results {
		if err != nil {
			r.result = errors.Join(r.result, err)
		}
	}
	r.mu.Unlock()
}

func (r *Runtime) drain(ctx context.Context, n *node) error {
	r.mu.Lock()
	idle := n.idle
	r.mu.Unlock()
	if err := r.await(ctx, n, "drain.idle", idle); err != nil {
		return &LifecycleError{ErrPhase, "drain", n.id, err}
	}
	if err := r.await(ctx, n, "drain.health", n.monitorDone); err != nil {
		return &LifecycleError{ErrPhase, "drain", n.id, err}
	}
	if d, ok := n.unit.(plugin.Drainer); ok {
		err := r.call(ctx, n, "drain", func() error { return d.Drain(n.bind(ctx)) })
		return n.drainResult(err)
	}
	return nil
}

// 单独的排空占用可以由成功 Stop 和任务退出共同消除，合并的其他错误始终保留。
func (n *node) drainResult(err error) error {
	if errors.Is(err, ErrBusy) {
		n.drainBusy = err
		return nil
	}
	return err
}

func (r *Runtime) await(ctx context.Context, n *node, phase string, ch <-chan struct{}) error {
	start := time.Now()
	err := waitFor(ctx, ch)
	if err != nil {
		r.record(n, phase, start, WaitTimeout, err)
	}
	return err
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
	if err := r.await(ctx, n, "stop.health", n.monitorDone); err != nil {
		return r.block(n, "stop.health", err)
	}
	if n.pending != nil {
		start := time.Now()
		select {
		case err := <-n.pending:
			n.pending = nil
			if n.pendingPhase == "drain" {
				err = n.drainResult(err)
			}
			if err != nil && !onlyCanceled(err) {
				errs = append(errs, &LifecycleError{ErrPhase, "cleanup", n.id, err})
			}
		case <-ctx.Done():
			r.record(n, "stop.pending", start, WaitTimeout, ctx.Err())
			return r.block(n, "stop.pending", ctx.Err())
		}
	}
	if r.blocked(n) {
		return errors.Join(append(errs, n.drainBusy)...)
	}
	stopConfirmed := false
	if s, ok := n.unit.(plugin.Stopper); ok && n.startEntered {
		if err := r.call(ctx, n, "stop", func() error { return s.Stop(n.bind(ctx)) }); err != nil {
			if n.pending != nil || uncertain(ctx, err) {
				errs = append(errs, n.drainBusy, r.block(n, "stop", err))
				return errors.Join(errs...)
			}
			errs = append(errs, err)
		} else {
			stopConfirmed = true
		}
	}
	r.mu.Lock()
	joined, idle := n.joined, n.idle
	r.mu.Unlock()
	if err := r.await(ctx, n, "stop.tasks", joined); err != nil {
		errs = append(errs, n.drainBusy, r.block(n, "stop.tasks", err))
	} else if err := r.await(ctx, n, "stop.idle", idle); err != nil {
		errs = append(errs, n.drainBusy, r.block(n, "stop.idle", err))
	} else {
		r.mu.Lock()
		taskBusy := n.taskBusy
		r.mu.Unlock()
		if taskBusy {
			errs = append(errs, r.block(n, "task", ErrBusy))
		}
		if n.drainBusy != nil && (!stopConfirmed || !onlyCause(n.drainBusy, ErrBusy)) {
			errs = append(errs, r.block(n, "drain", n.drainBusy))
		}
	}
	return errors.Join(errs...)
}

func (r *Runtime) release(ctx context.Context, n *node) error {
	if r.blocked(n) || !n.entered {
		return nil
	}
	err := r.call(ctx, n, "close", func() error { return n.unit.Close(n.bind(ctx)) })
	if n.pending != nil || uncertain(ctx, err) {
		return r.block(n, "close", err)
	}
	return err
}

func (r *Runtime) blocked(n *node) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(n.blockers) > 0
}

// 每个阻塞源只记录一条到各依赖的最短路径。After 仅约束顺序。
func (r *Runtime) block(n *node, phase string, cause error) error {
	reason := errorCode(cause)
	r.mu.Lock()
	defer r.mu.Unlock()
	paths := map[*entry][]string{n.entry: {n.id}}
	queue := []*entry{n.entry}
	var names []string
	for len(queue) > 0 {
		e := queue[0]
		queue = queue[1:]
		current := r.byEntry[e]
		current.blockers = append(current.blockers, Blocker{PluginID: n.id, Phase: phase, Reason: reason, Chain: paths[e]})
		names = append(names, e.id)
		for _, d := range e.resources {
			if _, ok := paths[d]; !ok {
				paths[d] = append(slices.Clone(paths[e]), d.id)
				queue = append(queue, d)
			}
		}
	}
	return &LifecycleError{ErrBusy, phase, n.id, fmt.Errorf("%v: %w", names, cause)}
}
