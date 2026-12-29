package server

import (
	"context"
	"net/http"

	"github.com/hwwadmin/yomi-boot/boot/transport/httpserver"

	"github.com/hwwadmin/yomi-boot/component/core/response"
	"github.com/hwwadmin/yomi-boot/component/core/router"
	"github.com/hwwadmin/yomi-boot/plugin"
	routerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/router"

	"github.com/gin-gonic/gin"
)

type Routing struct {
	Encoder        response.Encoder
	Registrars     []router.Registrar
	Middlewares    []gin.HandlerFunc
	AnonymousPaths []string
}

var Routes = plugin.Define[Routing]("http.routes")

// Wire 将业务装配纳入依赖图，路由构建失败与其他 Init 使用同一条回滚路径。
func Wire(needs []plugin.Port, wire func(context.Context, plugin.Scope) (Routing, error)) plugin.Definition {
	return plugin.Fixed("routes", plugin.Value(Routes, needs, wire, nil))
}

func Engine() plugin.Definition {
	return plugin.Configured("http.engine", routerplugin.SectionKey, func(c *routerplugin.BootConfig) plugin.Spec {
		cfg := c.ToConfig()
		spec := plugin.Value(httpserver.Handler, []plugin.Port{Routes.Port()}, func(_ context.Context, s plugin.Scope) (http.Handler, error) {
			routing := plugin.MustGet(s, Routes)
			chain, err := middlewares(s, routing)
			if err != nil {
				return nil, err
			}
			return router.NewRouter(cfg.RouterPrefixClean(), routing.Registrars, chain, cfg.TrustedProxies)
		}, nil)
		spec.Optional = []plugin.Port{Layers.Port()}
		return spec
	})
}

func Listener() plugin.Definition {
	return plugin.Configured("http.listen", routerplugin.SectionKey, func(c *routerplugin.BootConfig) plugin.Spec {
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
