// Package plugin 定义应用装配契约。能力在 Init 期间绑定，生命周期由 app 驱动。
package plugin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/task"
)

func Contribute[T any](s Scope, g capability.Group[T], v T) error { return s.Publish(g.Port(), v) }
func Collect[T any](s Scope, g capability.Group[T]) ([]T, error) {
	v, ok, err := s.Lookup(g.Port())
	if err != nil || !ok {
		return nil, err
	}
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("invalid group %v", g.Port())
	}
	out := make([]T, 0, len(items))
	for _, item := range items {
		value, ok := item.(T)
		if !ok {
			return nil, fmt.Errorf("invalid contribution %v", g.Port())
		}
		out = append(out, value)
	}
	return out, nil
}

// Definition 只声明选择逻辑。Decide 和 New 不得获取资源。
type Definition struct {
	fixed          bool
	Sections       []string // 非 nil 时只注入声明的配置段。
	ActivationKeys []string // 声明可承接的配置角色。是否启用由 Decide 决定。
	ID             string
	Decide         func(*config.Config) (Spec, error)
}

// Select 隔离可变配置。固定定义无需配置副本，声明段的定义仅能访问所选段。
func (d Definition) Select(c *config.Config) (Spec, error) {
	switch {
	case d.fixed:
		return d.Decide(nil)
	case d.Sections != nil:
		return d.Decide(c.CloneSections(d.Sections...))
	default:
		return d.Decide(c.Clone())
	}
}

// WithOptional 给已有定义追加可选依赖，已有的必需依赖仍然必需。原定义可继续使用。
func (d Definition) WithOptional(ports ...capability.Port) Definition {
	if len(ports) == 0 || d.Decide == nil {
		return d
	}
	decide, extra := d.Decide, slices.Clone(ports)
	d.Decide = func(c *config.Config) (Spec, error) {
		spec, err := decide(c)
		if err != nil || spec.Mode == ModeDisabled {
			return spec, err
		}
		spec.Optional = slices.Clone(spec.Optional)
		for _, p := range extra {
			if !slices.Contains(spec.Requires, p) && !slices.Contains(spec.Optional, p) {
				spec.Optional = append(spec.Optional, p)
			}
		}
		return spec, nil
	}
	return d
}

// EntryKind 标识启动入口。每个入口都须在自己的 Start 阶段登记常驻任务。
type EntryKind string

const (
	Listener EntryKind = "listener"
	Worker   EntryKind = "worker"
)

// Constraint 要求存在 IfPresent 的提供者同时发布 Require。Require 须在输入中声明。
type Constraint struct{ IfPresent, Require capability.Port }

// Mode 表示本次装配决定。零值不创建实例。
type Mode uint8

const (
	ModeDisabled Mode = iota
	ModeEnabled
	ModeFallback // 降级实现不能承接开启的配置，且不受 ReplaceImplementation 影响。
	ModeOnDemand // 仅在有消费者时装配，不能作为入口或承接配置开关。
)

// Spec 描述单次装配结果。手写普通插件时设置 ModeEnabled，或用 Value、JobSpec 构造。
type Spec struct {
	Mode     Mode
	Reason   string // 跳过此插件时的诊断信息
	Entry    EntryKind
	Provides []capability.Port
	Requires []capability.Port
	Optional []capability.Port
	New      func() Unit
	Advanced AdvancedOptions
}

// AdvancedOptions 供条件入口、适配器和有额外启停约束的插件使用。零值只按资源依赖编排。
type AdvancedOptions struct {
	RunIfAvailable []capability.Port // 无输出入口至少命中一项才运行，不授予资源读取权限。
	Constraints    []Constraint
	After          []string      // 只影响启动顺序
	CloseBefore    []string      // 仅约束 Close，不传播占用和上下文
	IntakeBlock    time.Duration // 显式配置的阻塞领取时长，0 使用适配器默认值。
}

func Fixed(id string, spec Spec) Definition {
	return Definition{fixed: true, ID: id, Decide: func(*config.Config) (Spec, error) { return spec, nil }}
}

func Disabled(reason string) Spec { return Spec{Mode: ModeDisabled, Reason: reason} }

// Scope 只在本节点的 Init 有效。依赖由构造函数传给业务对象。
type Scope interface {
	Lookup(capability.Port) (any, bool, error)
	Publish(capability.Port, any) error
}

func Find[T any](s Scope, k capability.Key[T]) (T, bool, error) {
	var zero T
	v, found, err := s.Lookup(k.Port())
	if err != nil || !found {
		return zero, false, err
	}
	value, ok := v.(T)
	if !ok {
		return zero, false, fmt.Errorf("能力类型不匹配: %v", k.Port())
	}
	return value, true, nil
}

func Get[T any](s Scope, k capability.Key[T]) (T, error) {
	v, ok, err := Find(s, k)
	if err == nil && !ok {
		err = fmt.Errorf("缺少能力: %v", k.Port())
	}
	return v, err
}

// MustGet 仅用于 Init。在计划已声明的必需依赖缺失时中止装配。
func MustGet[T any](s Scope, k capability.Key[T]) T {
	v, err := Get(s, k)
	if err != nil {
		panic(err)
	}
	return v
}

func Provide[T any](s Scope, k capability.Key[T], v T) error { return s.Publish(k.Port(), v) }

// ErrBusy 表示退出状态无法确认，运行时将保留本节点和资源依赖。
// 已退出但冲刷失败的 Stop / Close 应返回普通错误。只有单独的 Drain 占用可以由成功的 Stop 和任务退出解除。
var ErrBusy = errors.New("RESOURCE_BUSY")

// Unit 从进入 Init 起就可能被 Close，包括 Init 返回错误的场景。
type Unit interface {
	Init(context.Context, Scope) error
	Close(context.Context) error
}

type Starter interface {
	Start(context.Context, Tasks) error
}
type (
	HealthChecker interface{ Health(context.Context) error }
	Checker       interface{ Check(context.Context) error }
	Drainer       interface{ Drain(context.Context) error }
	// Stopper 在 Init 成功后参与停止或启动回滚，无需同时实现 Starter。
	Stopper interface{ Stop(context.Context) error }
)

// Tasks.Serve 立即启动监听，Loop 在应用就绪后才放行。常驻任务退出会通知应用。
type Tasks interface {
	task.Gate
	task.Loops
	Active() context.Context
}

// Work 的 Intake 用于领取任务，Active 用于已接收任务。成功准入后必须调用 done。
type Work = task.Work
