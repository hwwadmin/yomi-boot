package web

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/web/response"
	"github.com/hwwadmin/yomi-boot/web/router"
)

// Layer 是一个独立的 HTTP 中间件贡献。相同 Order 保持初始化顺序。
type Layer struct {
	Order   int
	Handler router.Middleware
}

var Layers = capability.DefineGroup[Layer]("http.middleware")

// Middleware 只在 Init 期间读取依赖。拥有独立生命周期的实现也可以直接发布 Layers。
func Middleware(order int, needs []capability.Port, build func(plugin.Scope) router.Middleware) plugin.Spec {
	return plugin.Spec{
		Mode:     plugin.ModeEnabled,
		Requires: needs,
		Provides: []capability.Port{Layers.Port()},
		New: func() plugin.Unit {
			return &plugin.Resource{Open: func(_ context.Context, s plugin.Scope) error {
				return plugin.Contribute(s, Layers, Layer{Order: order, Handler: build(s)})
			}}
		},
	}
}

func middlewares(s plugin.Scope, r Routing) ([]router.Middleware, error) {
	layers, err := plugin.Collect(s, Layers)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(layers, func(a, b Layer) int { return cmp.Compare(a.Order, b.Order) })
	chain := []router.Middleware{response.Middleware(r.Encoder)}
	for _, layer := range layers {
		if layer.Handler == nil {
			return nil, errors.New("http: nil middleware")
		}
		chain = append(chain, layer.Handler)
	}
	return append(chain, r.Middlewares...), nil
}
