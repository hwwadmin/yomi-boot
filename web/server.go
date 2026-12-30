package web

import (
	"context"
	"net/http"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/web/httpserver"
	"github.com/hwwadmin/yomi-boot/web/response"
	"github.com/hwwadmin/yomi-boot/web/router"
)

// Routing 描述应用提供的路由、响应编码和业务中间件。
type Routing struct {
	AnonymousPaths []string // nil 沿用鉴权配置，空切片明确不放行任何路径。
	Encoder        response.Encoder
	Registrars     []router.Registrar
	Middlewares    []router.Middleware
}

// NewListener 在启动监听前完成路由校验。中间件按传入顺序执行，最后进入业务中间件。
func NewListener(cfg router.Config, routes Routing, chain ...router.Middleware) (*httpserver.Listener, error) {
	middleware := []router.Middleware{response.Middleware(routes.Encoder)}
	middleware = append(middleware, chain...)
	middleware = append(middleware, routes.Middlewares...)
	h, err := router.NewRouter(cfg.RouterPrefixClean(), routes.Registrars, middleware, cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	server := &http.Server{
		Handler:           h,
		Addr:              cfg.ListenAddr(),
		ReadTimeout:       cfg.ReadTimeout(),
		WriteTimeout:      cfg.WriteTimeout(),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout(),
		IdleTimeout:       cfg.IdleTimeout(),
	}
	return &httpserver.Listener{Server: server}, nil
}

// Serve 登记监听入口，启动和关闭由 Runtime 驱动。
func Serve(r *app.Runtime, l *httpserver.Listener, bind func(context.Context) context.Context) {
	r.Manage("http.listen", app.Hooks{
		Entry: true,
		Start: l.Start,
		Drain: l.Drain,
		Stop:  l.Stop,
		Close: l.Close,
		Bind:  bind,
	})
}
