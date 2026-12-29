// Package plugin 定义应用装配契约。能力在 Init 期间绑定，生命周期由 boot/app 驱动。
package plugin

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/task"
)

// Port 同时标识能力名称和静态类型。相同类型的不同数据源使用不同名称。
type Port struct {
	name  string
	typ   reflect.Type
	group bool
}

func (p Port) Name() string   { return p.name }
func (p Port) Valid() bool    { return p.typ != nil && p.name != "" }
func (p Port) String() string { return fmt.Sprintf("%s (%v)", p.name, p.typ) }

// Accepts 同时拒绝未初始化的接口和装有 nil 指针的接口。
func (p Port) Accepts(v any) bool {
	if v == nil || !p.Valid() {
		return false
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if rv.IsNil() {
			return false
		}
	}
	return rv.Type().AssignableTo(p.typ)
}

type Key[T any] struct{ port Port }

func Define[T any](name string) Key[T] { return Key[T]{Port{name: name, typ: reflect.TypeFor[T]()}} }
func (k Key[T]) Port() Port            { return k.port }

// Group 允许多个插件各贡献一个同类型值。Collect 按初始化顺序返回独立切片。
type Group[T any] struct{ port Port }

func DefineGroup[T any](name string) Group[T] {
	return Group[T]{Port{name: name, typ: reflect.TypeFor[T](), group: true}}
}
func (g Group[T]) Port() Port                          { return g.port }
func (p Port) Grouped() bool                           { return p.group }
func (p Port) BindsContext() bool                      { return !p.group && p.typ == reflect.TypeFor[ContextBinder]() }
func Contribute[T any](s Scope, g Group[T], v T) error { return s.Publish(g.port, v) }
func Collect[T any](s Scope, g Group[T]) ([]T, error) {
	v, ok, err := s.Lookup(g.port)
	if err != nil || !ok {
		return nil, err
	}
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("invalid group %v", g.port)
	}
	out := make([]T, 0, len(items))
	for _, item := range items {
		value, ok := item.(T)
		if !ok {
			return nil, fmt.Errorf("invalid contribution %v", g.port)
		}
		out = append(out, value)
	}
	return out, nil
}

// Definition 只声明选择逻辑。Decide 和 New 不得获取资源。
type Definition struct {
	fixed          bool
	Sections       []string             // 非 nil 时只注入声明的配置段。
	ActivationKeys []string             // 显式布尔开关，Replace 默认继承，ActivatedBy() 清空。
	Context        []Key[ContextBinder] // Replace 默认继承，显式空切片清除。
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

// EntryKind 标识启动入口。每个入口都须在自己的 Start 阶段登记常驻任务。
type EntryKind string

const (
	Listener EntryKind = "listener"
	Worker   EntryKind = "worker"
)

// Constraint 要求存在 IfPresent 的提供者同时发布 Require。Require 须在输入中声明。
type Constraint struct{ IfPresent, Require Port }

type Spec struct {
	OnDemand       bool          // 仅在装配清单需要其输出时启用的适配器。
	RunIfAvailable []Port        // 无输出入口至少命中一项才运行。同名但类型或分组不符会报错。
	IntakeBlock    time.Duration // 显式配置的阻塞领取时长，0 使用适配器默认值。
	Constraints    []Constraint
	Fallback       bool // 配置明确关闭时提供的降级实现，移除它不构成启用配置冲突。
	Entry          EntryKind
	Enabled        bool
	Reason         string
	Provides       []Port
	Requires       []Port
	Optional       []Port
	After          []string // 只影响启动顺序
	CloseBefore    []string // 仅约束 Close，不传播占用和上下文
	New            func() Unit
}

func Fixed(id string, spec Spec) Definition {
	return Definition{fixed: true, ID: id, Decide: func(*config.Config) (Spec, error) { return spec, nil }}
}

func Disabled(reason string) Spec { return Spec{Reason: reason} }

// Scope 只在本节点的 Init 有效。依赖由构造函数传给业务对象。
type Scope interface {
	Lookup(Port) (any, bool, error)
	Publish(Port, any) error
}

func Find[T any](s Scope, k Key[T]) (T, bool, error) {
	var zero T
	v, found, err := s.Lookup(k.port)
	if err != nil || !found {
		return zero, false, err
	}
	value, ok := v.(T)
	if !ok {
		return zero, false, fmt.Errorf("能力类型不匹配: %v", k.port)
	}
	return value, true, nil
}

func Get[T any](s Scope, k Key[T]) (T, error) {
	v, ok, err := Find(s, k)
	if err == nil && !ok {
		err = fmt.Errorf("缺少能力: %v", k.port)
	}
	return v, err
}

// MustGet 仅用于 Init。在计划已声明的必需依赖缺失时中止装配。
func MustGet[T any](s Scope, k Key[T]) T {
	v, err := Get(s, k)
	if err != nil {
		panic(err)
	}
	return v
}

func Provide[T any](s Scope, k Key[T], v T) error { return s.Publish(k.port, v) }

// ErrBusy 表示退出状态无法确认，运行时将保留本节点和资源依赖。
// 已退出但冲刷失败的 Stop / Close 应返回普通错误。只有单独的 Drain 占用可以由成功的 Stop 和任务退出解除。
var ErrBusy = errors.New("RESOURCE_BUSY")

// Unit 从进入 Init 起就可能被 Close，包括 Init 返回错误的场景。
type Unit interface {
	Init(context.Context, Scope) error
	Close(context.Context) error
}

// ContextBinder 将实例的日志、追踪等上下文值传给依赖本节点的插件。
// 只允许从传入上下文派生值，不能替换其取消信号或截止时间。按依赖顺序执行。
type ContextBinder interface {
	BindContext(context.Context) context.Context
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
