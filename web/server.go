package web

import (
	"context"
	"net/http"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/web/httpserver"
	"github.com/hwwadmin/yomi-boot/web/response"
	"github.com/hwwadmin/yomi-boot/web/router"
)

type Routing struct {
	Encoder     response.Encoder
	Registrars  []router.Registrar
	Middlewares []router.Middleware
}

var Routes = capability.Define[Routing]("http.routes")

// Wire 将业务装配纳入依赖图，路由构建失败与其他 Init 使用同一条回滚路径。
func Wire(needs []capability.Port, wire func(context.Context, plugin.Scope) (Routing, error)) plugin.Definition {
	return plugin.Fixed("routes", plugin.Value(Routes, needs, wire, nil))
}

func Engine() plugin.Definition {
	return plugin.Configured("http.engine", SectionKey, func(c *BootConfig) plugin.Spec {
		cfg := c.ToConfig()
		spec := plugin.Value(httpserver.Handler, []capability.Port{Routes.Port()}, func(_ context.Context, s plugin.Scope) (http.Handler, error) {
			routing := plugin.MustGet(s, Routes)
			chain, err := middlewares(s, routing)
			if err != nil {
				return nil, err
			}
			return router.NewRouter(cfg.RouterPrefixClean(), routing.Registrars, chain, cfg.TrustedProxies)
		}, nil)
		spec.Optional = []capability.Port{Layers.Port()}
		return spec
	})
}

func Listener() plugin.Definition {
	return plugin.Configured("http.listen", SectionKey, func(c *BootConfig) plugin.Spec {
		cfg := c.ToConfig()
		return httpserver.Spec(func() *http.Server {
			return &http.Server{
				Addr:              cfg.ListenAddr(),
				ReadTimeout:       cfg.ReadTimeout(),
				WriteTimeout:      cfg.WriteTimeout(),
				ReadHeaderTimeout: cfg.ReadHeaderTimeout(),
				IdleTimeout:       cfg.IdleTimeout(),
			}
		})
	})
}
