package plugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/capability"
)

// Resource 适配没有独立运行阶段的资源。创建后即登记清理函数，发布失败仍能回滚。
type Resource struct {
	Open    func(context.Context, Scope) error
	Release func(context.Context) error
}

func (r *Resource) Init(ctx context.Context, s Scope) error { return r.Open(ctx, s) }
func (r *Resource) Close(ctx context.Context) error {
	if r.Release == nil {
		return nil
	}
	release := r.Release
	r.Release = nil
	return release(ctx)
}

// Value 声明单一能力。只为本节点拥有的资源传入 closeFn。
func Value[T any](k capability.Key[T], needs []capability.Port, open func(context.Context, Scope) (T, error), closeFn func(context.Context, T) error) Spec {
	return Spec{
		Mode:     ModeEnabled,
		Provides: []capability.Port{k.Port()},
		Requires: needs,
		New: func() Unit {
			r := &Resource{}
			r.Open = func(ctx context.Context, s Scope) error {
				v, err := open(ctx, s)
				if err != nil {
					return err
				}
				if closeFn != nil && k.Port().Accepts(v) {
					r.Release = func(ctx context.Context) error { return closeFn(ctx, v) }
				}
				return Provide(s, k, v)
			}
			return r
		},
	}
}

// MonitoredResource 在 Open 成功时登记周期健康探针，由宿主统一管理时限和退出。
type MonitoredResource struct {
	Resource
	Probe func(context.Context) error
}

func (r *MonitoredResource) Health(ctx context.Context) error { return r.Probe(ctx) }
