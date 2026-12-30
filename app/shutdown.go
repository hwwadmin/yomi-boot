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
	r.stages = append(r.stages, StageTiming{Stage: state, StartedAt: time.Now(), Deadline: end})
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
	r.stages[len(r.stages)-1].FinishedAt = time.Now()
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
	if r.resource(n) == Protected {
		return nil
	}
	if d, ok := n.unit.(plugin.Drainer); ok {
		err := r.call(ctx, n, "drain", func() error { return d.Drain(n.bind(ctx)) })
		return n.lifecycle.drainResult(err)
	}
	return nil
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

func (r *Runtime) stopHealth(ctx context.Context, n *node) error {
	if err := r.await(ctx, n, "stop.health", n.monitorDone); err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		n.health.ProbeUnfinished = true
		if !errors.Is(n.health.Err, ErrBusy) {
			n.health.record(err)
		}
		return r.blockLocked(n, "stop.health", err)
	}
	return nil
}

func (r *Runtime) stop(ctx context.Context, n *node) error {
	healthErr := r.stopHealth(ctx, n)
	pendingErr := r.settlePending(ctx, n)
	// 资源保护禁止调用实例钩子，已登记任务仍须在同一截止点前退出并汇报错误。
	var stopErr error
	confirmed := false
	if r.resource(n) == Acquired {
		if s, ok := n.unit.(plugin.Stopper); ok {
			stopErr = r.call(ctx, n, "stop", func() error { return s.Stop(n.bind(ctx)) })
			if n.lifecycle.pending != nil || uncertain(ctx, stopErr) {
				stopErr = r.block(n, "stop", stopErr)
			}
			confirmed = stopErr == nil
		}
	}
	return errors.Join(healthErr, pendingErr, stopErr, r.joinWork(ctx, n, confirmed))
}

func (r *Runtime) joinWork(ctx context.Context, n *node, confirmed bool) error {
	r.mu.Lock()
	joined, idle := n.joined, n.idle
	r.mu.Unlock()
	// 所有等待共用 stop 截止点。超时后仍检查其他通道，记录每个未完成的条件。
	var blocked error
	for _, wait := range []struct {
		phase string
		done  <-chan struct{}
	}{
		{"stop.tasks", joined}, {"stop.idle", idle},
	} {
		if err := r.await(ctx, n, wait.phase, wait.done); err != nil {
			blocked = errors.Join(blocked, r.block(n, wait.phase, err))
		}
	}
	if blocked != nil {
		return errors.Join(n.lifecycle.drainBusy, blocked)
	}
	if err := n.lifecycle.drainBusy; err != nil {
		if r.resource(n) == Protected {
			return err
		}
		if !confirmed || !onlyCause(err, ErrBusy) {
			return r.block(n, "drain", err)
		}
		r.markRecovered(n, "drain")
	}
	return nil
}

func (r *Runtime) release(ctx context.Context, n *node) error {
	switch r.resource(n) {
	case Acquiring, Acquired:
	default:
		return nil
	}
	err := r.call(ctx, n, "close", func() error { return n.unit.Close(n.bind(ctx)) })
	if n.lifecycle.pending != nil || uncertain(ctx, err) {
		return r.block(n, "close", err)
	}
	if err != nil {
		r.setResource(n, ReleaseFailed)
	} else {
		r.setResource(n, Released)
	}
	return err
}

// 每个阻塞源只记录一条到各依赖的最短路径。After 仅约束顺序。
func (r *Runtime) block(n *node, phase string, cause error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.blockLocked(n, phase, cause)
}

// 调用方持有 mu。任务和探针在通知停机前标记整条资源链，避免停机钩子抢先执行。
func (r *Runtime) blockLocked(n *node, phase string, cause error) error {
	reason := errorCode(cause)
	paths := map[*entry][]string{n.entry: {n.id}}
	queue := []*entry{n.entry}
	var names []string
	for len(queue) > 0 {
		e := queue[0]
		queue = queue[1:]
		current := r.byEntry[e]
		current.lifecycle.resource = Protected
		current.lifecycle.blockers = append(current.lifecycle.blockers, Blocker{PluginID: n.id, Phase: phase, Reason: reason, Chain: paths[e]})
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
