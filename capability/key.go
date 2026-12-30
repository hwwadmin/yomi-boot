// Package capability 定义类型化的资源键和资源组，不依赖配置加载或应用运行时。
package capability

import (
	"context"
	"fmt"
	"reflect"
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
func (g Group[T]) Port() Port     { return g.port }
func (p Port) Grouped() bool      { return p.group }
func (p Port) BindsContext() bool { return !p.group && p.typ == reflect.TypeFor[ContextBinder]() }

// ContextBinder 将实例的日志、追踪等上下文值传给依赖本节点的插件。
// 只允许从传入上下文派生值，不能替换其取消信号或截止时间。按依赖顺序执行。
type ContextBinder interface {
	BindContext(context.Context) context.Context
}
