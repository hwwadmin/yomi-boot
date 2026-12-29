// Package plugin 定义应用装配契约。能力在 Init 期间绑定，生命周期由 boot/app 驱动。
package plugin

import (
	"context"
	"fmt"
	"reflect"

	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/task"
)

// Port 同时标识能力名称和静态类型。相同类型的不同数据源使用不同名称。
type Port struct {
	name string
	typ  reflect.Type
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

func Define[T any](name string) Key[T] { return Key[T]{Port{name, reflect.TypeFor[T]()}} }
func (k Key[T]) Port() Port            { return k.port }

// Definition 只声明选择逻辑。Decide 和 New 不得获取资源。
type Definition struct {
	Section string // 指定配置段的定义移除后，Build 仍检查该段是否显式启用。
	ID      string
	Decide  func(*config.Config) (Spec, error)
}

// EntryKind 仅用于计划预览，实际常驻任务仍须在 Start 阶段登记。
type EntryKind string

const (
	Listener EntryKind = "listener"
	Worker   EntryKind = "worker"
)

type Spec struct {
	Fallback bool // 配置明确关闭时提供的降级实现，移除它不构成启用配置冲突。
	Entry    EntryKind
	Enabled  bool
	Reason   string
	Provides []Port
	Requires []Port
	Optional []Port
	After    []string
	New      func() Unit
}

func Fixed(id string, spec Spec) Definition {
	return Definition{ID: id, Decide: func(*config.Config) (Spec, error) { return spec, nil }}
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
	Checker interface{ Check(context.Context) error }
	Drainer interface{ Drain(context.Context) error }
	Stopper interface{ Stop(context.Context) error }
)

// Tasks.Serve 立即启动监听，Loop 在应用就绪后才放行。常驻任务退出会通知应用。
type Tasks interface {
	// Ready 在首次通过全部启动检查时关闭。启动失败只取消 Active。
	Ready() <-chan struct{}
	Active() context.Context
	Serve(string, func(Work) error) error
	Loop(string, func(Work) error) error
}

// Work 的 Intake 用于领取任务，Active 用于已接收任务。成功准入后必须调用 done。
type Work = task.Work
