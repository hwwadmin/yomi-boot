package server

import (
	"context"
	"net/http"

	"github.com/hwwadmin/yomi-boot/boot/transport/httpserver"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/response"
	"github.com/hwwadmin/yomi-boot/component/core/router"
	"github.com/hwwadmin/yomi-boot/plugin"
	routerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/router"

	"github.com/gin-gonic/gin"
)

type Routing struct {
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
	return plugin.Definition{ID: "http.engine", Decide: func(c *config.Config) (plugin.Spec, error) {
		cfg := config.MustSection[routerplugin.BootConfig](c, routerplugin.SectionKey).ToConfig()
		return plugin.Value(httpserver.Handler, dependencies(c), func(_ context.Context, s plugin.Scope) (http.Handler, error) {
			if !response.Registered() {
				response.MustRegister(response.DefaultEncoder{})
			}
			logger.SetupGin()
			routing := plugin.MustGet(s, Routes)
			return router.NewRouter(cfg.RouterPrefixClean(), routing.Registrars, middlewares(c, s, routing), cfg.TrustedProxies)
		}, nil), nil
	}}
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
