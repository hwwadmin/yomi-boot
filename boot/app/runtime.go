package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hwwadmin/yomi-boot/internal/telemetry"
	"github.com/hwwadmin/yomi-boot/plugin"
)

type State string

// PhaseResult 只保留有限的阶段结果。原始错误仅通过事件和终态返回。
type PhaseResult struct {
	Outcome         PhaseOutcome
	StartedAt       time.Time
	ErrorCode       string
	PluginID, Phase string
	Duration        time.Duration
	Failed          bool
	Recovered       bool
}

const (
	Planned      State = "planned"
	Initializing State = "initializing"
	Starting     State = "starting"
	Checking     State = "checking"
	Running      State = "running"
	Quiescing    State = "quiescing"
	Draining     State = "draining"
	Stopping     State = "stopping"
	Closing      State = "closing"
	Stopped      State = "stopped"
	Failed       State = "failed"
)

type Event struct {
	Outcome         PhaseOutcome
	PluginID, Phase string
	State           State
	Inflight, Tasks int
	Duration        time.Duration
	Err             error
}

// ComponentStats 是当前应用的组件观测值。
type ComponentStats = telemetry.Snapshot

// Blocker 给出阻塞源和从它到被保护资源的依赖路径。
type Blocker struct {
	PluginID, Phase, Reason string
	Chain                   []string
}
type PhaseOutcome string

const (
	HookReturned     PhaseOutcome = "returned"
	HookReturnedLate PhaseOutcome = "returned_late"
	HookInterrupted  PhaseOutcome = "interrupted"
	HookNotStarted   PhaseOutcome = "not_started"
	WaitTimeout      PhaseOutcome = "wait_timeout"
)

type Snapshot struct {
	Skipped       []Skip
	Resources     map[string]ResourceState
	Shutdown      ShutdownStatus
	Admitting     bool
	Health        map[string]HealthStatus
	Degraded      bool
	TaskDetails   []TaskStatus
	Blockers      []Blocker
	Components    ComponentStats
	Ready         bool
	History       []PhaseResult
	DroppedEvents uint64
	State         State
	Inflight      map[string]int
	Tasks         map[string]int
	Phases        map[string]string
	Busy          []string
	Err           error
}

// Runtime 只有 Run 驱动阶段。停止、故障、业务准入共享同一把短锁，钩子在锁外执行。
type Runtime struct {
	meter          telemetry.Meter
	opts           Options
	graph          graph
	nodes          []*node
	byEntry        map[*entry]*node
	intake, active context.Context
	pause, cancel  context.CancelFunc
	open, done     chan struct{}
	events         chan Event

	mu            sync.Mutex
	state         State
	stopAt        time.Time
	finishedAt    time.Time
	stages        []StageTiming
	resume        chan struct{}
	pauses        atomic.Uint64
	cancelStart   context.CancelFunc
	result        error
	history       []PhaseResult
	droppedEvents uint64
}

type node struct {
	*entry
	unit           plugin.Unit
	binders        []plugin.ContextBinder
	intake, active context.Context
	lifecycle      lifecycle
	monitorDone    chan struct{}
	// 以下运行期字段在 Runtime.mu 下读写。
	phase       string
	inflight    int
	idle        chan struct{}
	tasks       int
	joined      chan struct{}
	taskDetails []*TaskStatus
	health      healthState
}

func newRuntime(o Options, g graph) *Runtime {
	r := &Runtime{opts: o, graph: g, state: Planned, open: make(chan struct{}), done: make(chan struct{})}
	base := r.meter.Bind(context.Background())
	r.intake, r.pause = context.WithCancel(base)
	r.active, r.cancel = context.WithCancel(base)
	r.byEntry = make(map[*entry]*node)
	for _, e := range g.order {
		n := &node{entry: e, lifecycle: lifecycle{resource: NotAcquired}}
		r.byEntry[e] = n
		r.nodes = append(r.nodes, n)
	}
	return r
}

func (n *node) bind(ctx context.Context) context.Context {
	for _, b := range n.binders {
		ctx = b.BindContext(ctx)
	}
	return ctx
}

func (r *Runtime) Plan() Plan { return r.graph.plan(r.opts) }

func (r *Runtime) Snapshot() Snapshot {
	stats := r.meter.Snapshot()
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Snapshot{
		Skipped:       slices.Clone(r.graph.skipped),
		Components:    stats,
		Resources:     make(map[string]ResourceState, len(r.nodes)),
		Shutdown:      r.shutdownStatus(time.Now()),
		Admitting:     r.state == Running && r.resume == nil,
		Health:        make(map[string]HealthStatus),
		State:         r.state,
		Ready:         r.state == Running,
		History:       slices.Clone(r.history),
		DroppedEvents: r.droppedEvents,
		Inflight:      make(map[string]int),
		Tasks:         make(map[string]int),
		Phases:        make(map[string]string),
		Err:           r.result,
	}
	for _, n := range r.nodes {
		if n.health.ProbeRunning || !n.health.CheckedAt.IsZero() {
			s.Health[n.id] = n.health.HealthStatus
			if !n.health.CheckedAt.IsZero() && !n.health.Healthy && n.health.Policy != Informational {
				s.Degraded = true
				s.Ready = false
			}
		}
		s.Resources[n.id] = n.lifecycle.resource
		s.Inflight[n.id] = n.inflight
		s.Tasks[n.id] = n.tasks
		for _, detail := range n.taskDetails {
			s.TaskDetails = append(s.TaskDetails, *detail)
		}
		s.Phases[n.id] = n.phase
		if len(n.lifecycle.blockers) > 0 {
			for _, b := range n.lifecycle.blockers {
				b.Chain = slices.Clone(b.Chain)
				s.Blockers = append(s.Blockers, b)
			}
			s.Busy = append(s.Busy, n.id)
		}
	}
	return s
}

func (r *Runtime) Wait(ctx context.Context) error {
	if err := waitFor(ctx, r.done); err != nil {
		return err
	}
	return r.result
}

func (r *Runtime) RequestStop(cause error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requestStop(cause)
}

// requestStop 要求已持有 mu。先关闭入口，再广播取消拉取。业务 context 暂不取消。
func (r *Runtime) requestStop(cause error) {
	if r.state == Stopped || r.state == Failed {
		return
	}
	if cause != nil {
		r.result = errors.Join(r.result, cause)
	}
	if !r.stopAt.IsZero() {
		return
	}
	r.stopAt = time.Now()
	r.pause()
	if r.state == Planned {
		r.cancel()
		r.finish()
		return
	}
	r.state = Quiescing
	r.cancelStart()
}

func (r *Runtime) finish() {
	r.finishedAt = time.Now()
	r.state = Stopped
	if r.result != nil {
		r.state = Failed
	}
	if r.events != nil {
		close(r.events)
		r.events = nil
	}
	close(r.done)
}

func (r *Runtime) Run(ctx context.Context) error {
	r.mu.Lock()
	if r.state != Planned {
		r.mu.Unlock()
		return ErrState
	}
	if ctx.Err() != nil {
		r.requestStop(nil)
		r.mu.Unlock()
		return nil
	}
	// Build 允许检查纯资源计划，执行前先拒绝缺少业务入口的应用。
	if !r.opts.AllowNoEntry && !slices.ContainsFunc(r.nodes, func(n *node) bool { return n.spec.Entry != "" }) {
		r.requestStop(fmt.Errorf("%w: no listener or worker registered", ErrConfig))
		r.mu.Unlock()
		return r.result
	}
	start, cancel := context.WithTimeout(r.meter.Bind(ctx), r.opts.StartupTimeout)
	r.cancelStart = cancel
	r.state = Initializing
	if r.opts.Observer != nil {
		r.events = make(chan Event, 64)
		go r.observe(r.events)
	}
	r.mu.Unlock()
	defer cancel()
	stopSignal := context.AfterFunc(ctx, func() { r.RequestStop(nil) })
	defer stopSignal()

	err := r.start(start)
	cancel()
	if err != nil {
		if onlyCanceled(err) && (ctx.Err() != nil || r.intake.Err() != nil) {
			err = nil
		}
		r.RequestStop(err)
	}
	<-r.intake.Done()
	r.shutdown()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finish()
	return r.result
}

func (r *Runtime) observe(events <-chan Event) {
	for event := range events {
		_ = protect(func() error { r.opts.Observer(event); return nil })
	}
}

func (r *Runtime) start(ctx context.Context) error {
	values := make(map[plugin.Port]any)
	for _, n := range r.nodes {
		for _, key := range n.bindings {
			if b, ok := values[key].(plugin.ContextBinder); ok {
				n.binders = append(n.binders, b)
			}
		}
		s := &scope{spec: n.spec, inputs: values, outputs: make(map[plugin.Port]any)}
		err := r.startHook(ctx, n, "init", func() error {
			n.intake, n.active = n.bind(r.intake), n.bind(r.active)
			ctx := n.bind(ctx)
			n.unit = n.spec.New()
			if n.unit == nil {
				return fmt.Errorf("%w: nil unit", ErrContract)
			}
			if _, explicit := r.opts.HealthPolicies[n.id]; explicit {
				if _, ok := n.unit.(plugin.HealthChecker); !ok {
					return fmt.Errorf("%w: %s has no health probe", ErrContract, n.id)
				}
			}
			if n.spec.Entry != "" {
				if _, ok := n.unit.(plugin.Starter); !ok {
					return fmt.Errorf("%w: %s entry has no Start", ErrContract, n.id)
				}
			}
			r.setResource(n, Acquiring)
			if err := n.unit.Init(ctx, s); err != nil {
				return err
			}
			r.setResource(n, Acquired)
			if err := ctx.Err(); err != nil {
				return err
			}
			return s.finish(true)
		})
		if err != nil {
			_ = s.finish(false)
			return err
		}
	}
	if err := r.advance(ctx, Starting); err != nil {
		return err
	}
	for _, n := range r.nodes {
		if starter, ok := n.unit.(plugin.Starter); ok {
			if err := r.startTasks(ctx, n, starter); err != nil {
				return err
			}
		}
	}
	if err := r.advance(ctx, Checking); err != nil {
		return err
	}
	for _, n := range r.nodes {
		if c, ok := n.unit.(plugin.Checker); ok {
			if err := r.startHook(ctx, n, "check", func() error { return c.Check(n.bind(ctx)) }); err != nil {
				return err
			}
		}
	}
	if err := r.startMonitors(ctx); err != nil {
		return err
	}
	return r.advance(ctx, Running)
}

func (r *Runtime) advance(ctx context.Context, state State) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !r.stopAt.IsZero() {
		return context.Canceled
	}
	r.state = state
	if state == Running {
		close(r.open)
	}
	return nil
}

// call 不在超时时并发调用同一实例的下一个钩子。pending 由关闭路径继续观察。
func (r *Runtime) call(ctx context.Context, n *node, phase string, fn func() error) error {
	t := time.Now()
	r.mu.Lock()
	n.phase = phase
	r.mu.Unlock()
	finish := func(outcome PhaseOutcome, err error) error {
		if err != nil {
			code := ErrPhase
			if errors.Is(err, ErrContract) {
				code = ErrContract
			}
			err = &LifecycleError{code, phase, n.id, err}
		}
		r.record(n, phase, t, outcome, err)
		return err
	}
	if err := ctx.Err(); err != nil {
		return finish(HookNotStarted, err)
	}
	// 正常返回用无缓冲通道交接。中断时先写入原始事件，再让钩子自行补记结果。
	// 迟到的结果无需额外的等待协程，即使 Run 已结束也能完成记录。
	done := make(chan error)
	interrupted := make(chan *pendingHook, 1)
	go func() {
		err := protect(fn)
		select {
		case done <- err:
		case p := <-interrupted:
			r.record(n, phase+".late", t, HookReturnedLate, err)
			p.result <- err
		}
	}()
	select {
	case err := <-done:
		return finish(HookReturned, err)
	case <-ctx.Done():
		err := finish(HookInterrupted, ctx.Err())
		n.lifecycle.pending = &pendingHook{phase: phase, result: make(chan error, 1)}
		interrupted <- n.lifecycle.pending
		return err
	}
}

func (r *Runtime) record(n *node, phase string, started time.Time, outcome PhaseOutcome, err error) {
	duration := time.Since(started)
	code := errorCode(err)
	r.mu.Lock()
	defer r.mu.Unlock()
	if outcome != HookReturnedLate {
		n.phase = phase + ".done"
		if err != nil {
			n.phase = phase + ".failed"
		}
	}
	r.history = append(r.history, PhaseResult{Outcome: outcome, StartedAt: started, ErrorCode: code, PluginID: n.id, Phase: phase, Duration: duration, Failed: err != nil})
	if r.events != nil {
		event := Event{Outcome: outcome, PluginID: n.id, Phase: phase, State: r.state, Inflight: n.inflight, Tasks: n.tasks, Duration: duration, Err: err}
		select {
		case r.events <- event:
		default:
			r.droppedEvents++
		}
	}
}
