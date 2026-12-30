// Package app 管理单次启动、任务准入和有界停机。
package app

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hwwadmin/yomi-boot/task"
)

// Options 指定启动和停机的总时限。零值分别使用 30 秒和 20 秒。
type Options struct {
	StartupTimeout  time.Duration
	ShutdownTimeout time.Duration
}

func (o *Options) defaults() error {
	if o.StartupTimeout == 0 {
		o.StartupTimeout = 30 * time.Second
	}
	if o.ShutdownTimeout == 0 {
		o.ShutdownTimeout = 20 * time.Second
	}
	if o.StartupTimeout <= 0 || o.ShutdownTimeout/4 <= 0 {
		return fmt.Errorf("%w: invalid startup/shutdown budgets", ErrConfig)
	}
	return nil
}

// 各阶段共用首次停机时刻，为强停和释放各保留四分之一预算。
func (o Options) stopBudget() time.Duration {
	return o.ShutdownTimeout - o.ShutdownTimeout/4
}

// ValidateIntakeBlock 检查不可立即取消的领取操作能否在停止预算内结束。
func (r *Runtime) ValidateIntakeBlock(d time.Duration) error {
	if stop := r.opts.stopBudget(); d < 0 || d >= stop {
		return fmt.Errorf("%w: intake block %s must be shorter than stop deadline %s", ErrConfig, d, stop)
	}
	return nil
}

// Hooks 描述一个资源的生命周期。Start 按登记顺序调用，停机各阶段按逆序调用。
// Bind 可为该资源的回调和常驻任务附加上下文值，应保留原有的取消信号。
type Hooks struct {
	Entry bool // 业务入口必须在 Start 中登记常驻任务。
	Start func(context.Context, task.Group) error
	Drain func(context.Context) error
	Stop  func(context.Context) error
	Close func(context.Context) error
	Bind  func(context.Context) context.Context
}

type resource struct {
	id              string
	hooks           Hooks
	status          ResourceState
	inflight, tasks int
}

func (n *resource) bind(ctx context.Context) context.Context {
	if n.hooks.Bind != nil {
		return n.hooks.Bind(ctx)
	}
	return ctx
}

// Manage 在启动函数内按取得顺序登记资源。启动回滚与停机都按登记逆序释放。
func (r *Runtime) Manage(name string, hooks Hooks) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.settingUp {
		panic(ErrState)
	}
	if name == "" || slices.ContainsFunc(r.resources, func(n *resource) bool { return n.id == name }) {
		panic(fmt.Errorf("%w: empty or duplicate resource name %q", ErrContract, name))
	}
	r.resources = append(r.resources, &resource{id: name, hooks: hooks, status: Acquired})
}

func (r *Runtime) validateEntries() error {
	var hasEntry bool
	for _, n := range r.resources {
		if !n.hooks.Entry {
			continue
		}
		if n.hooks.Start == nil {
			return fmt.Errorf("%w: %s entry has no Start", ErrContract, n.id)
		}
		hasEntry = true
	}
	if !hasEntry {
		return fmt.Errorf("%w: no listener or worker registered", ErrConfig)
	}
	return nil
}
