package app

import (
	"context"
	"time"

	"github.com/hwwadmin/yomi-boot/plugin"
)

// HealthStatus 保留最近一次探测结果，与启动时仅执行一次的 Check 分开。
type HealthStatus struct {
	CheckedAt time.Time
	Healthy   bool
	ErrorCode string
	Err       error
}

func (r *Runtime) startMonitors() {
	if r.opts.HealthInterval == 0 {
		return
	}
	for _, n := range r.nodes {
		if probe, ok := n.unit.(plugin.HealthChecker); ok {
			n.monitorDone = make(chan struct{})
			go r.monitor(n, probe)
		}
	}
}

// 每个节点至多一个未返回的探针。超时立即报告降级，实际退出后才允许重试或清理资源。
func (r *Runtime) monitor(n *node, probe plugin.HealthChecker) {
	defer close(n.monitorDone)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-n.intake.Done():
			return
		case <-timer.C:
		}
		if n.intake.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(n.intake, r.opts.HealthTimeout)
		result := make(chan error, 1)
		go func() { result <- protect(func() error { return probe.Health(ctx) }) }()
		select {
		case err := <-result:
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			r.reportHealth(n, err)
		case <-ctx.Done():
			r.reportHealth(n, ctx.Err())
			<-result
		}
		cancel()
		timer.Reset(r.opts.HealthInterval)
	}
}

func (r *Runtime) reportHealth(n *node, err error) {
	h := HealthStatus{CheckedAt: time.Now(), Healthy: err == nil, ErrorCode: errorCode(err), Err: err}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == Running {
		n.health = h
	}
}
