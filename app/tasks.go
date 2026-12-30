package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hwwadmin/yomi-boot/task"
)

// names 仅在所属 Start 执行期间有效，登记窗口和任务计数都受 Runtime.mu 保护。
type taskGroup struct {
	runtime        *Runtime
	owner          *resource
	names          map[string]bool
	intake, active context.Context
}

func (r *Runtime) startTasks(ctx context.Context, n *resource) error {
	g := &taskGroup{runtime: r, owner: n, names: make(map[string]bool)}
	err := r.call(ctx, n, "start", func(ctx context.Context) error {
		g.intake, g.active = n.bind(r.intake), n.bind(r.active)
		return n.hooks.Start(ctx, g)
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	count := len(g.names)
	g.names = nil
	if err == nil && n.hooks.Entry && count == 0 && ctx.Err() == nil {
		return &LifecycleError{ErrContract, "start", n.id, errors.New("entry registered no tasks")}
	}
	return err
}

func (g *taskGroup) Ready() <-chan struct{}  { return g.runtime.open }
func (g *taskGroup) Active() context.Context { return g.active }
func (g *taskGroup) Intake() context.Context { return g.intake }

func (g *taskGroup) Serve(name string, fn func(task.Work) error) error {
	return g.register(name, fn, false)
}

func (g *taskGroup) Loop(name string, fn func(task.Work) error) error {
	return g.register(name, fn, true)
}

func (g *taskGroup) register(name string, fn func(task.Work) error, waitReady bool) error {
	r := g.runtime
	r.mu.Lock()
	defer r.mu.Unlock()
	if g.names == nil {
		return ErrState
	}
	if name == "" || fn == nil || g.names[name] {
		return fmt.Errorf("%w: invalid or duplicate task %q", ErrContract, name)
	}
	if r.state != Starting {
		return context.Canceled
	}
	g.names[name] = true
	r.tasks++
	g.owner.tasks++
	go g.run(name, fn, waitReady)
	return nil
}

func (g *taskGroup) run(name string, fn func(task.Work) error, waitReady bool) {
	r, n := g.runtime, g.owner
	var err error
	if !waitReady || task.WaitReady(r.intake, r.open) == nil {
		w := task.Work{
			MaxIntakeBlock: max(time.Nanosecond, r.opts.stopBudget()/3),
			Intake:         g.intake,
			Active:         g.active,
			Admit:          func() (func(), bool) { return r.admit(n) },
		}
		err = protect(func() error { return fn(w) })
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	normalStop := r.state == Stopping && (err == nil || onlyCanceled(err))
	if r.state != Stopped && !normalStop {
		if err == nil {
			err = errors.New("unexpected return")
		}
		var cause error = &LifecycleError{ErrTaskExited, name, n.id, err}
		if errors.Is(err, ErrBusy) {
			cause = r.blockLocked(n.id, "task", cause)
		}
		r.requestStopLocked(cause)
	}
	n.tasks--
	r.tasks--
	if r.tasks == 0 && r.state == Stopping {
		close(r.joined)
	}
}

func (r *Runtime) admit(n *resource) (func(), bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != Running {
		return nil, false
	}
	n.inflight++
	r.inflight++
	return sync.OnceFunc(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		n.inflight--
		r.inflight--
		if r.inflight == 0 && r.state == Stopping {
			close(r.idle)
		}
	}), true
}
