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
	for n.intake.Err() == nil {
		ctx, cancel := context.WithTimeout(n.intake, r.opts.HealthTimeout)
		result := make(chan error, 1)
		go func() { result <- protect(func() error { return probe.Health(ctx) }) }()
		var err error
		var timedOut bool
		select {
		case err = <-result:
			if ctx.Err() != nil && !errors.Is(err, ErrBusy) {
				err = ctx.Err()
			}
		case <-ctx.Done():
			err = ctx.Err()
			timedOut = true
		}
		cancel()
		r.reportHealth(n, policy, err)
		if first != nil {
			var failure error
			if err != nil && policy == Critical {
				failure = &LifecycleError{ErrPhase, "health", n.id, err}
			}
			first <- failure
			first = nil
		}
		if timedOut {
			// 探针可能在超时或停机之后才报告仍占用依赖，不能将其降为普通超时。
			if late := <-result; errors.Is(late, ErrBusy) {
				r.reportHealth(n, policy, late)
				return
			}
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

func (r *Runtime) reportHealth(n *node, policy HealthPolicy, err error) {
	busy := errors.Is(err, ErrBusy)
	now := time.Now()
	h := HealthStatus{Policy: policy, CheckedAt: now, Healthy: err == nil, ErrorCode: errorCode(err), Err: err}
	r.mu.Lock()
	defer r.mu.Unlock()
	// 停机时忽略普通取消，但仍保留超时后才返回的资源占用。
	if !busy && r.state != Checking && r.state != Running {
		return
	}
	h.ChangedAt = n.health.ChangedAt
	h.LastHealthyAt = n.health.LastHealthyAt
	if h.ChangedAt.IsZero() || h.Healthy != n.health.Healthy {
		h.ChangedAt = now
	}
	if h.Healthy {
		h.LastHealthyAt = now
	}
	n.health = h
	if busy {
		r.requestStop(r.blockLocked(n, "health", err))
		return
	}
	if policy != Critical || !r.opts.PauseOnCriticalFailure {
		return
	}
	blocked := false
	for _, other := range r.nodes {
		if other.health.Policy == Critical && !other.health.Healthy {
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
