package boot

import (
	"github.com/hwwadmin/yomi-boot/boot/base"
	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/web"
	"github.com/hwwadmin/yomi-boot/web/middleware"
	"github.com/hwwadmin/yomi-boot/web/middleware/cors"
	"github.com/hwwadmin/yomi-boot/web/middleware/httplog"
	"github.com/hwwadmin/yomi-boot/web/middleware/httptrace"
	"github.com/hwwadmin/yomi-boot/web/router"
)

// 标准预设各自声明配置和能力。裁剪某一段不影响其他中间件。
func standardMiddleware() []plugin.Definition {
	return []plugin.Definition{
		plugin.ConfiguredIfPresent("http.cors", CORSSectionKey, func(c *CORSConfig) plugin.Spec {
			if !c.EnabledOrDefault() {
				return plugin.Disabled("cors.enabled=false")
			}
			return web.Middleware(100, nil, func(plugin.Scope) router.Middleware { return cors.Middleware(c.ToConfig()) })
		}).ActivatedBy(CORSSectionKey + ".enabled"),
		plugin.Fixed("http.trace", web.Middleware(200, nil, func(plugin.Scope) router.Middleware { return httptrace.Middleware() })),
		plugin.ConfiguredIfPresent("http.access", base.LogSectionKey, func(c *base.LogConfig) plugin.Spec {
			if !c.Access.EnabledOrDefault() {
				return plugin.Disabled("log.access.enabled=false")
			}
			return web.Middleware(400, []capability.Port{base.Log.Port()}, func(plugin.Scope) router.Middleware { return httplog.Middleware(c.Access) })
		}).ActivatedBy(base.LogSectionKey + ".access.enabled"),
		plugin.Fixed("http.recovery", web.Middleware(500, nil, func(plugin.Scope) router.Middleware { return middleware.Recovery() })),
		plugin.Configured("http.guard", web.SectionKey, func(c *web.BootConfig) plugin.Spec {
			return web.Middleware(600, nil, func(plugin.Scope) router.Middleware { return middleware.Guard(c.ToConfig()) })
		}),
	}
}
