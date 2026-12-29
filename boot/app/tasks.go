package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hwwadmin/yomi-boot/plugin"
)

type TaskState string

const (
	TaskWaiting  TaskState = "waiting"
	TaskRunning  TaskState = "running"
	TaskExited   TaskState = "exited"
	TaskCanceled TaskState = "canceled"
	TaskFailed   TaskState = "failed"
)

// TaskStatus 按登记顺序保留最后状态。原始错误仅用于诊断，不进入指标标签。
type TaskStatus struct {
	PluginID, Name        string
	State                 TaskState
	StartedAt, FinishedAt time.Time
	Err                   error
}

// tasks 只接受所属 Start 阶段的登记。
type tasks struct {
	mu    sync.Mutex
	r     *Runtime
	n     *node
	names map[string]bool
}

// 入口校验属于 Start 阶段。只有钩子成功返回后，调用方才读取登记数。
func (r *Runtime) startTasks(ctx context.Context, n *node, starter plugin.Starter) (int, error) {
	group := &tasks{r: r, n: n, names: make(map[string]bool)}
	var registered int
	err := r.startHook(ctx, n, "start", func() error {
		if err := starter.Start(n.bind(ctx), group); err != nil {
			return err
		}
		registered = group.seal()
		if n.spec.Entry != "" && registered == 0 && ctx.Err() == nil {
			return fmt.Errorf("%w: %s entry registered no tasks", ErrContract, n.spec.Entry)
		}
		return nil
	})
	if err != nil {
		// 中断或 panic 时也要在回滚前禁止迟到的登记。
		group.seal()
		return 0, err
	}
	return registered, nil
}

func (g *tasks) seal() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	count := len(g.names)
	g.names = nil
	return count
}

func (g *tasks) Serve(name string, fn func(plugin.Work) error) error {
	return g.register(name, fn, false)
}

func (g *tasks) Loop(name string, fn func(plugin.Work) error) error {
	return g.register(name, fn, true)
}

func (g *tasks) register(name string, fn func(plugin.Work) error, wait bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.names == nil {
		return ErrState
	}
	if name == "" || fn == nil || g.names[name] {
		return fmt.Errorf("%w: invalid or duplicate task %q", ErrContract, name)
	}
	r, n := g.r, g.n
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != Starting {
		return context.Canceled
	}
	if n.tasks == 0 {
		n.joined = make(chan struct{})
	}
	n.tasks++
	g.names[name] = true
	detail := &TaskStatus{PluginID: n.id, Name: name, State: TaskWaiting}
	n.taskDetails = append(n.taskDetails, detail)
	go r.runTask(n, detail, fn, wait)
	return nil
}

func (r *Runtime) runTask(n *node, detail *TaskStatus, fn func(plugin.Work) error, wait bool) {
	if wait {
		select {
		case <-r.open:
		case <-r.intake.Done():
		}
	}
	var err error
	started := !wait || r.intake.Err() == nil
	if started {
		r.mu.Lock()
		detail.State = TaskRunning
		detail.StartedAt = time.Now()
		r.mu.Unlock()
		w := plugin.Work{
			MaxIntakeBlock: r.opts.budget().MaxIntakeBlock,
			Intake:         n.intake, Active: n.active,
			PauseCount:  r.pauses.Load,
			AwaitResume: r.awaitResume,
			Admit:       func() (func(), bool) { return r.admit(n) },
		}
		err = protect(func() error { return fn(w) })
	}
	canceled := onlyCanceled(err)
	busy := errors.Is(err, ErrBusy)
	r.mu.Lock()
	defer r.mu.Unlock()
	detail.FinishedAt = time.Now()
	detail.State = TaskExited
	if !started || canceled {
		detail.State = TaskCanceled
	}
	if r.stopAt.IsZero() || (err != nil && !canceled) {
		if err == nil {
			err = errors.New("unexpected return")
		}
		detail.State = TaskFailed
		detail.Err = err
		var cause error = &LifecycleError{ErrTaskExited, detail.Name, n.id, err}
		if busy {
			cause = r.blockLocked(n, "task", cause)
		}
		r.requestStop(cause)
	}
	n.tasks--
	if n.tasks == 0 {
		close(n.joined)
	}
}

func (r *Runtime) admit(n *node) (func(), bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != Running || r.resume != nil {
		return nil, false
	}
	if n.inflight == 0 {
		n.idle = make(chan struct{})
	}
	n.inflight++
	return sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		n.inflight--
		if n.inflight == 0 {
			close(n.idle)
		}
	}), true
}

func (g *tasks) Ready() <-chan struct{} { return g.r.open }

func (g *tasks) Active() context.Context { return g.n.active }

func (g *tasks) Intake() context.Context { return g.n.intake }
