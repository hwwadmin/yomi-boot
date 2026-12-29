package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hwwadmin/yomi-boot/plugin"
)

type State string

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
	PluginID, Phase string
	Duration        time.Duration
	Err             error
}

type Snapshot struct {
	State    State
	Inflight map[string]int
	Tasks    map[string]int
	Phases   map[string]string
	Busy     []string
	Err      error
}

// Runtime 只有 Run 驱动阶段。停止、故障、业务准入共享同一把短锁，钩子在锁外执行。
type Runtime struct {
	opts           Options
	graph          graph
	nodes          []*node
	intake, active context.Context
	pause, cancel  context.CancelFunc
	open, done     chan struct{}
	events         chan Event

	mu          sync.Mutex
	state       State
	stopAt      time.Time
	cancelStart context.CancelFunc
	result      error
}

type node struct {
	*entry
	unit                  plugin.Unit
	entered, startEntered bool
	pending               <-chan error
	// 以下运行期字段在 Runtime.mu 下读写。
	phase    string
	inflight int
	idle     chan struct{}
	tasks    int
	joined   chan struct{}
	busy     bool
}

func newRuntime(o Options, g graph) *Runtime {
	r := &Runtime{opts: o, graph: g, state: Planned, open: make(chan struct{}), done: make(chan struct{})}
	r.intake, r.pause = context.WithCancel(context.Background())
	r.active, r.cancel = context.WithCancel(context.Background())
	for _, e := range g.order {
		r.nodes = append(r.nodes, &node{entry: e})
	}
	return r
}

func (r *Runtime) Plan() Plan { return r.graph.plan() }

func (r *Runtime) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Snapshot{
		State:    r.state,
		Inflight: make(map[string]int),
		Tasks:    make(map[string]int),
		Phases:   make(map[string]string),
		Err:      r.result,
	}
	for _, n := range r.nodes {
		s.Inflight[n.id] = n.inflight
		s.Tasks[n.id] = n.tasks
		s.Phases[n.id] = n.phase
		if n.busy {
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
	r.state = Stopped
	if r.result != nil {
		r.state = Failed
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
	start, cancel := context.WithTimeout(ctx, r.opts.StartupTimeout)
	r.cancelStart = cancel
	r.state = Initializing
	r.mu.Unlock()
	defer cancel()
	stopSignal := context.AfterFunc(ctx, func() { r.RequestStop(nil) })
	defer stopSignal()
	if r.opts.Observer != nil {
		r.events = make(chan Event, 64)
		go r.observe()
		defer close(r.events)
	}

	err := r.start(start)
	cancel()
	if err != nil {
		if errors.Is(err, context.Canceled) && (ctx.Err() != nil || r.intake.Err() != nil) {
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

func (r *Runtime) observe() {
	for event := range r.events {
		_ = protect(func() error { r.opts.Observer(event); return nil })
	}
}

func (r *Runtime) start(ctx context.Context) error {
	values := make(map[plugin.Port]any)
	for _, n := range r.nodes {
		s := &scope{spec: n.spec, inputs: values, outputs: make(map[plugin.Port]any)}
		err := r.call(ctx, n, "init", func() error {
			n.unit = n.spec.New()
			if n.unit == nil {
				return fmt.Errorf("%w: nil unit", ErrContract)
			}
			n.entered = true
			return n.unit.Init(ctx, s)
		})
		contractErr := s.finish(err == nil)
		if err != nil {
			return err
		}
		if contractErr != nil {
			return &LifecycleError{ErrContract, "init", n.id, contractErr}
		}
	}
	if err := r.advance(ctx, Starting); err != nil {
		return err
	}
	count := 0
	for _, n := range r.nodes {
		if starter, ok := n.unit.(plugin.Starter); ok {
			group := &tasks{r: r, n: n, names: make(map[string]bool)}
			err := r.call(ctx, n, "start", func() error {
				n.startEntered = true
				return starter.Start(ctx, group)
			})
			count += group.seal()
			if err != nil {
				return err
			}
		}
	}
	if err := r.advance(ctx, Checking); err != nil {
		return err
	}
	for _, n := range r.nodes {
		if c, ok := n.unit.(plugin.Checker); ok {
			if err := r.call(ctx, n, "check", func() error { return c.Check(ctx) }); err != nil {
				return err
			}
		}
	}
	if count == 0 {
		return fmt.Errorf("%w: no listener or worker registered", ErrConfig)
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
func (r *Runtime) call(ctx context.Context, n *node, phase string, fn func() error) (err error) {
	t := time.Now()
	r.mu.Lock()
	n.phase = phase
	r.mu.Unlock()
	defer func() {
		if err != nil {
			err = &LifecycleError{ErrPhase, phase, n.id, err}
		}
		r.mu.Lock()
		if err == nil {
			n.phase = phase + ".done"
		} else {
			n.phase = phase + ".failed"
		}
		r.mu.Unlock()
		if r.events != nil {
			select {
			case r.events <- Event{n.id, phase, time.Since(t), err}:
			default:
			}
		}
	}()
	if err = ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- protect(fn) }()
	select {
	case err = <-done:
		return err
	case <-ctx.Done():
		n.pending = done
		return ctx.Err()
	}
}
