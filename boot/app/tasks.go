package app

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/hwwadmin/yomi-boot/plugin"
)

// tasks 只接受所属 Start 阶段的登记。
type tasks struct {
	mu    sync.Mutex
	r     *Runtime
	n     *node
	names map[string]bool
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
	go r.runTask(n, name, fn, wait)
	return nil
}

func (r *Runtime) runTask(n *node, name string, fn func(plugin.Work) error, wait bool) {
	if wait {
		select {
		case <-r.open:
		case <-r.intake.Done():
		}
	}
	var err error
	if !wait || r.intake.Err() == nil {
		w := plugin.Work{Intake: n.intake, Active: n.active, Admit: func() (func(), bool) { return r.admit(n) }}
		err = protect(func() error { return fn(w) })
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopAt.IsZero() || (err != nil && !onlyCanceled(err)) {
		if err == nil {
			err = errors.New("unexpected return")
		}
		r.requestStop(&LifecycleError{ErrTaskExited, name, n.id, err})
	}
	n.tasks--
	if n.tasks == 0 {
		close(n.joined)
	}
}

func (r *Runtime) admit(n *node) (func(), bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != Running {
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
