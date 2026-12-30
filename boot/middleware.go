package boot

import (
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/component/common/httprecord/recordhttp"
	"github.com/hwwadmin/yomi-boot/component/common/token"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/cors"
	"github.com/hwwadmin/yomi-boot/component/core/handler"
	"github.com/hwwadmin/yomi-boot/component/core/httpguard"
	"github.com/hwwadmin/yomi-boot/component/core/logger/httplog"
	"github.com/hwwadmin/yomi-boot/component/core/router"
	"github.com/hwwadmin/yomi-boot/component/core/traceid/httptrace"
	"github.com/hwwadmin/yomi-boot/plugin"
	corsplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/cors"
	httprecordplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/httprecord"
	loggerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/logger"
	routerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/router"
	tokenplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/token"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
	"github.com/hwwadmin/yomi-boot/plugin/contract/tokens"
)

// 标准预设各自声明配置和能力。裁剪某一段不影响其他中间件。
func standardMiddleware() []plugin.Definition {
	return []plugin.Definition{
		sectionMiddleware("http.cors", corsplugin.SectionKey, func(c *corsplugin.BootConfig) plugin.Spec {
			if !c.EnabledOrDefault() {
				return plugin.Disabled("cors.enabled=false")
			}
			return server.Middleware(100, nil, func(plugin.Scope) router.Middleware { return cors.Middleware(c.ToConfig()) })
		}).ActivatedBy(corsplugin.SectionKey + ".enabled"),
		plugin.Fixed("http.trace", server.Middleware(200, nil, func(plugin.Scope) router.Middleware { return httptrace.Middleware() })),
		recordMiddleware(),
		sectionMiddleware("http.access", loggerplugin.SectionKey, func(c *loggerplugin.BootConfig) plugin.Spec {
			if !c.ToConfig().Access.EnabledOrDefault() {
				return plugin.Disabled("log.access.enabled=false")
			}
			return server.Middleware(400, []plugin.Port{base.Log.Port()}, func(plugin.Scope) router.Middleware { return httplog.Middleware(c.ToConfig().Access) })
		}).ActivatedBy(loggerplugin.SectionKey + ".access.enabled"),
		plugin.Fixed("http.recovery", server.Middleware(500, nil, func(plugin.Scope) router.Middleware { return handler.Recovery() })),
		plugin.Configured("http.guard", routerplugin.SectionKey, func(c *routerplugin.BootConfig) plugin.Spec {
			return server.Middleware(600, nil, func(plugin.Scope) router.Middleware { return httpguard.Middleware(c.ToConfig()) })
		}),
		sectionMiddleware("http.token", tokenplugin.SectionKey, func(c *tokenplugin.BootConfig) plugin.Spec {
			if !c.EnabledOrDefault() {
				return plugin.Disabled("token.enabled=false")
			}
			return server.Middleware(700, []plugin.Port{tokens.Service.Port(), server.Routes.Port()}, func(s plugin.Scope) router.Middleware {
				cfg := c.ToConfig()
				if paths := plugin.MustGet(s, server.Routes).AnonymousPaths; paths != nil {
					cfg.SkipValidatePaths = paths
				}
				return token.Middleware(plugin.MustGet(s, tokens.Service), cfg)
			})
		}),
	}
}

func sectionMiddleware[T any](id, key string, selectSpec func(*T) plugin.Spec) plugin.Definition {
	return plugin.Definition{ID: id, Sections: []string{key}, Decide: func(c *config.Config) (plugin.Spec, error) {
		if !c.Has(key) {
			return plugin.Disabled(key + " section removed"), nil
		}
		return selectSpec(config.MustSection[T](c, key)), nil
	}}
}

func recordMiddleware() plugin.Definition {
	const key = httprecordplugin.SectionKey
	d := plugin.Definition{ID: "http.record", Sections: []string{key}, Decide: func(c *config.Config) (plugin.Spec, error) {
		if !c.Has(key) {
			return plugin.Disabled("http_record section removed"), nil
		}
		cfg := config.MustSection[httprecordplugin.BootConfig](c, key).ToConfig()
		if !cfg.MiddlewareEnabled {
			return plugin.Disabled("http_record.middleware_enabled=false"), nil
		}
		if err := cfg.Validate(); err != nil {
			return plugin.Spec{}, err
		}
		needs := []plugin.Port{records.Service.Port(), base.App.Port(), base.Masking.Port()}
		return server.Middleware(300, needs, func(s plugin.Scope) router.Middleware {
			return recordhttp.Middleware(plugin.MustGet(s, records.Service), cfg, plugin.MustGet(s, base.App), plugin.MustGet(s, base.Masking), token.SessionIdentity)
		}), nil
	}}
	return d.ActivatedBy(key + ".middleware_enabled")
}
