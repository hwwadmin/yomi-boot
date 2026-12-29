package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hwwadmin/yomi-boot/plugin"
)

type HealthPolicy string

const (
	Critical      HealthPolicy = "critical"
	Degradable    HealthPolicy = "degradable"
	Informational HealthPolicy = "informational"
)

type HealthStatus struct {
	Policy                              HealthPolicy
	CheckedAt, ChangedAt, LastHealthyAt time.Time
	Healthy                             bool
	ErrorCode                           string
	Err                                 error
	ProbeRunning                        bool // 当前探针尚未返回
	ProbeUnfinished                     bool // 曾未能在 stop.health 截止前退出，迟到的结果不能解除保护
	ProbeTimeouts                       uint64
}

type healthState struct {
	HealthStatus
	countedTimeout bool // 同一轮的等待超时、停机超时和迟到结果只计一次
}

func (h *healthState) record(err error) {
	now := time.Now()
	if h.CheckedAt.IsZero() || h.Healthy != (err == nil) {
		h.ChangedAt = now
	}
	h.Healthy, h.CheckedAt = err == nil, now
	h.Err, h.ErrorCode = err, errorCode(err)
	if h.Healthy {
		h.LastHealthyAt = now
	}
	if !h.countedTimeout && errors.Is(err, context.DeadlineExceeded) {
		h.ProbeTimeouts++
		h.countedTimeout = true
	}
}

func (b *Builder) validateHealth(selected map[string]*entry) error {
	for id, policy := range b.opts.HealthPolicies {
		if selected[id] == nil {
			return fmt.Errorf("%w: inactive or unknown health target %s", ErrConfig, id)
		}
		switch policy {
		case Critical, Degradable, Informational:
		default:
			return fmt.Errorf("%w: invalid health policy %q for %s", ErrConfig, policy, id)
		}
	}
	return nil
}

// 首次探测与启动 Check 都在开门前结束。显式策略即使没有周期检查也执行一次。
func (r *Runtime) startMonitors(ctx context.Context) error {
	first := make(chan error, len(r.nodes))
	count := 0
	for _, n := range r.nodes {
		policy, explicit := r.opts.HealthPolicies[n.id]
		probe, ok := n.unit.(plugin.HealthChecker)
		if !ok || (!explicit && r.opts.HealthInterval == 0) {
			continue
		}
		if !explicit {
			policy = Degradable
		}
		count++
		n.monitorDone = make(chan struct{})
		go r.monitor(n, probe, policy, first)
	}
	for range count {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-first:
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// 每个节点最多有一个未退出探针。超时可以先报告，清理与下次探测必须等实际返回。
func (r *Runtime) monitor(n *node, probe plugin.HealthChecker, policy HealthPolicy, first chan<- error) {
	defer close(n.monitorDone)
	for {
		r.mu.Lock()
		if n.intake.Err() != nil {
			r.mu.Unlock()
			return
		}
		n.health.Policy = policy
		n.health.ProbeRunning = true
		n.health.countedTimeout = false
		r.mu.Unlock()

		ctx, cancel := context.WithTimeout(n.intake, r.opts.HealthTimeout)
		result := make(chan error, 1)
		go func() { result <- protect(func() error { return probe.Health(ctx) }) }()
		var err error
		var pending bool
		select {
		case err = <-result:
			if ctx.Err() != nil && !errors.Is(err, ErrBusy) {
				err = ctx.Err()
			}
		case <-ctx.Done():
			err = ctx.Err()
			pending = true
		}
		cancel()
		r.reportHealth(n, err, pending)
		if first != nil {
			var failure error
			if err != nil && policy == Critical {
				failure = &LifecycleError{ErrPhase, "health", n.id, err}
			}
			first <- failure
			first = nil
		}
		if pending {
			// 探针可能在超时或停机之后才报告仍占用依赖，不能将其降为普通超时。
			late := <-result
			if errors.Is(late, ErrBusy) {
				r.reportHealth(n, late, false)
				return
			}
			r.mu.Lock()
			n.health.ProbeRunning = false
			r.mu.Unlock()
		}
		interval := r.opts.HealthInterval
		if interval == 0 {
			// 单次检查只有降级失败会持续影响就绪状态，复查到首次恢复即结束。
			if policy != Degradable || err == nil {
				return
			}
			interval = time.Second
		}
		select {
		case <-n.intake.Done():
			return
		case <-r.open:
		}
		select {
		case <-n.intake.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (r *Runtime) reportHealth(n *node, err error, pending bool) {
	busy := errors.Is(err, ErrBusy)
	r.mu.Lock()
	defer r.mu.Unlock()
	n.health.ProbeRunning = pending
	// 停机时忽略普通取消，但仍保留超时后才返回的资源占用。
	if !busy && r.state != Checking && r.state != Running {
		return
	}
	n.health.record(err)
	if busy {
		r.requestStop(r.blockLocked(n, "health", err))
		return
	}
	if n.health.Policy != Critical || !r.opts.PauseOnCriticalFailure {
		return
	}
	blocked := false
	for _, other := range r.nodes {
		if other.health.Policy == Critical && !other.health.CheckedAt.IsZero() && !other.health.Healthy {
			blocked = true
			break
		}
	}
	if blocked && r.resume == nil {
		r.pauses.Add(1)
		r.resume = make(chan struct{})
	}
	if !blocked && r.resume != nil {
		close(r.resume)
		r.resume = nil
	}
}

func (r *Runtime) awaitResume() error {
	for {
		r.mu.Lock()
		resume, running := r.resume, r.state == Running
		r.mu.Unlock()
		if !running {
			return context.Canceled
		}
		if resume == nil {
			return nil
		}
		select {
		case <-r.intake.Done():
			return r.intake.Err()
		case <-resume:
		}
	}
}
