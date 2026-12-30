package boot

import (
	"github.com/hwwadmin/yomi-boot/web/middleware"
	"github.com/hwwadmin/yomi-boot/web/router"
)

// Middleware 在链路追踪之后、访问日志之前插入 afterTrace，供访问记录等组件使用。
// web.NewListener 在请求保护之后追加业务中间件。
func (c Config) Middleware(afterTrace ...router.Middleware) []router.Middleware {
	var chain []router.Middleware
	if c.CORS.EnabledOrDefault() {
		chain = append(chain, middleware.CORS(c.CORS.ToConfig()))
	}
	chain = append(chain, middleware.Trace())
	chain = append(chain, afterTrace...)
	if c.Log.Access.EnabledOrDefault() {
		chain = append(chain, middleware.AccessLog(c.Log.Access))
	}
	return append(chain, middleware.Recovery(), middleware.Guard(c.HTTP.ToConfig()))
}
