package router

import (
	"net/http"

	"github.com/hwwadmin/yomi-boot/component/core/logger"
)

// MustNewRouter 创建 HTTP 路由，失败时 log + panic
func MustNewRouter(routerName string, registrars []Registrar, middlewares []Middleware, trustedProxies []string) http.Handler {
	engine, err := NewRouter(routerName, registrars, middlewares, trustedProxies)
	if err != nil {
		logger.ErrorWithoutCtx("路由初始化失败", "error", err)
		panic(err)
	}
	return engine
}
