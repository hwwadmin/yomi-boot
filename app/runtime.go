package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hwwadmin/yomi-boot/metrics/meter"
)

// State 表示应用所处的生命周期阶段。只有 Running 接受新工作。
type State string

const (
	Created  State = "created"
	Starting State = "starting"
	Running  State = "running"
	Stopping State = "stopping"
	Stopped  State = "stopped"
)

// Runtime 由 Run 驱动一次。登记、准入和停止共用同一把锁，回调始终在锁外运行。
type Runtime struct {
	opts                       Options
	meter                      meter.Meter
	setup                      func(context.Context, *Runtime) error
	intake, active             context.Context
	cancelIntake, cancelActive context.CancelFunc
	open, done                 chan struct{}
	pending                    *pendingHook // 只有 Run 访问，串行调用至多留下一个未返回的钩子。

	mu                 sync.Mutex
	state              State
	settingUp          bool
	resources          []*resource
	cancelStart        context.CancelFunc
	inflight, tasks    int
	idle, joined       chan struct{}
	stopAt, finishedAt time.Time
	blockers           []Blocker
	result             error
}

// New 创建单次运行的应用。Run 启动时才调用 setup 构造并登记资源。
func New(o Options, setup func(context.Context, *Runtime) error) *Runtime {
	r := &Runtime{
		opts:   o,
		setup:  setup,
		state:  Created,
		open:   make(chan struct{}),
		done:   make(chan struct{}),
		idle:   make(chan struct{}),
		joined: make(chan struct{}),
	}
	base := r.meter.Bind(context.Background())
	r.intake, r.cancelIntake = context.WithCancel(base)
	r.active, r.cancelActive = context.WithCancel(base)
	return r
}

// Run 执行启动函数，放行任务并等待停机。每个 Runtime 只能执行一次。
func (r *Runtime) Run(ctx context.Context) error {
	r.mu.Lock()
	if r.state != Created {
		r.mu.Unlock()
		return ErrState
	}
	if ctx.Err() != nil {
		r.requestStopLocked(nil)
		r.mu.Unlock()
		return nil
	}
	if err := r.opts.defaults(); err != nil {
		r.requestStopLocked(err)
		r.mu.Unlock()
		return err
	}
	startup, cancel := context.WithTimeout(r.meter.Bind(ctx), r.opts.StartupTimeout)
	r.cancelStart = cancel
	r.state = Starting
	r.settingUp = true
	r.mu.Unlock()

	stopWatching := context.AfterFunc(ctx, func() { r.RequestStop(nil) })
	defer stopWatching()
	err := r.start(startup)
	cancel()
	if err != nil {
		if onlyCanceled(err) && (ctx.Err() != nil || r.intake.Err() != nil) {
			err = nil
		}
		r.RequestStop(err)
	}

	<-r.intake.Done()
	err = r.shutdown(r.stopAt)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.result = errors.Join(r.result, err)
	r.finishLocked()
	return r.result
}

func (r *Runtime) start(ctx context.Context) error {
	if err := r.initialize(ctx); err != nil {
		return err
	}
	if err := r.validateEntries(); err != nil {
		return err
	}
	for _, n := range r.resources {
		if n.hooks.Start == nil {
			continue
		}
		if err := r.startTasks(ctx, n); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	r.state = Running
	close(r.open)
	return nil
}

// 构造函数超时后，先等它交还资源再回滚。停止期限过后拒绝一切迟到的登记。
func (r *Runtime) initialize(ctx context.Context) error {
	setup := r.setup
	r.setup = nil
	result := async(func() error {
		if setup == nil {
			return fmt.Errorf("%w: missing setup", ErrConfig)
		}
		return setup(ctx, r)
	})
	var err error
	select {
	case err = <-result:
	case <-ctx.Done():
		r.RequestStop(nil)
		select {
		case late := <-result:
			err = errors.Join(ctx.Err(), late)
		case <-time.After(time.Until(r.stopAt.Add(r.opts.stopBudget()))):
			err = errors.Join(ctx.Err(), ErrBusy)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settingUp = false
	if errors.Is(err, ErrBusy) {
		r.recordBlockerLocked("app", "setup", err)
	}
	if err != nil {
		return &LifecycleError{ErrPhase, "setup", "app", err}
	}
	return ctx.Err()
}

// Wait 等待 Run 结束。取消 ctx 只会中止等待，不会打断清理。
func (r *Runtime) Wait(ctx context.Context) error {
	if err := waitFor(ctx, r.done); err != nil {
		return err
	}
	return r.result
}

// RequestStop 停止接收新工作。首次请求确定停机截止时间，后续错误合并到 Run 的结果。
func (r *Runtime) RequestStop(cause error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requestStopLocked(cause)
}

// 调用方持有 mu。先禁止新任务和新工作，再通知消费者停收，已经准入的工作继续运行。
func (r *Runtime) requestStopLocked(cause error) {
	if r.state == Stopped {
		return
	}
	if cause != nil {
		if errors.Is(cause, ErrBusy) && len(r.blockers) == 0 {
			r.recordBlockerLocked("app", "stop", cause)
		}
		r.result = errors.Join(r.result, cause)
	}
	if r.state == Stopping {
		return
	}
	r.stopAt = time.Now()
	if r.state == Created {
		r.cancelIntake()
		r.cancelActive()
		r.finishLocked()
		return
	}
	r.state = Stopping
	r.cancelStart()
	if r.inflight == 0 {
		close(r.idle)
	}
	if r.tasks == 0 {
		close(r.joined)
	}
	r.cancelIntake()
}

func (r *Runtime) finishLocked() {
	r.finishedAt = time.Now()
	r.state = Stopped
	close(r.done)
}
