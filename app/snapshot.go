package app

import (
	"slices"
	"time"

	"github.com/hwwadmin/yomi-boot/metrics/meter"
)

// ResourceState 表示资源是否已释放或因退出结果不明而受到保护。
type ResourceState string

const (
	Acquired      ResourceState = "acquired"
	Protected     ResourceState = "protected"
	Released      ResourceState = "released"
	ReleaseFailed ResourceState = "release_failed"
)

// Blocker 记录触发全局保护的原因。尚未释放的资源在快照中标为 Protected。
type Blocker struct{ Resource, Phase, Reason string }

// ShutdownStatus 从首次停机请求开始计时，结束后保留最终耗时和剩余预算。
type ShutdownStatus struct {
	StartedAt, FinishedAt time.Time
	Elapsed, Remaining    time.Duration
}

// Snapshot 的 State 表示进度。停止后通过 Err 判断是否正常退出。
type Snapshot struct {
	State           State
	Err             error
	Resources       map[string]ResourceState
	Inflight, Tasks map[string]int
	Blockers        []Blocker
	Shutdown        ShutdownStatus
	Components      meter.Snapshot
}

// Snapshot 返回当前资源和任务状态。组件指标可能包含外部回调，先在锁外采集。
func (r *Runtime) Snapshot() Snapshot {
	stats := r.meter.Snapshot()
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Snapshot{
		State:      r.state,
		Err:        r.result,
		Components: stats,
		Blockers:   slices.Clone(r.blockers),
		Resources:  make(map[string]ResourceState, len(r.resources)),
		Inflight:   make(map[string]int, len(r.resources)),
		Tasks:      make(map[string]int, len(r.resources)),
	}
	for _, n := range r.resources {
		state := n.status
		if state == Acquired && len(r.blockers) > 0 {
			state = Protected
		}
		s.Resources[n.id] = state
		s.Inflight[n.id], s.Tasks[n.id] = n.inflight, n.tasks
	}
	if !r.stopAt.IsZero() {
		elapsed := time.Since(r.stopAt)
		if !r.finishedAt.IsZero() {
			elapsed = r.finishedAt.Sub(r.stopAt)
		}
		s.Shutdown = ShutdownStatus{
			StartedAt:  r.stopAt,
			FinishedAt: r.finishedAt,
			Elapsed:    elapsed,
			Remaining:  max(0, r.opts.ShutdownTimeout-elapsed),
		}
	}
	return s
}
