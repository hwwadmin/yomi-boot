// HTTP 中间件链装配。

package server

import (
	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/token"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/cors"
	"github.com/hwwadmin/yomi-boot/component/core/handler"
	"github.com/hwwadmin/yomi-boot/component/core/httpguard"
	"github.com/hwwadmin/yomi-boot/component/core/logger/ginlog"
	"github.com/hwwadmin/yomi-boot/component/core/response"
	"github.com/hwwadmin/yomi-boot/component/core/traceid/gintrace"
	"github.com/hwwadmin/yomi-boot/plugin"
	corsplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/cors"
	httprecordplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/httprecord"
	loggerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/logger"
	routerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/router"
	tokenplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/token"
	"github.com/hwwadmin/yomi-boot/plugin/contract/auth"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"

	"github.com/gin-gonic/gin"
)

func dependencies(c *config.Config) []plugin.Port {
	deps := []plugin.Port{Routes.Port(), base.App.Port(), base.Masking.Port(), base.Log.Port()}
	if config.MustSection[httprecordplugin.BootConfig](c, httprecordplugin.SectionKey).EnabledOrDefault() {
		deps = append(deps, records.Service.Port())
	}
	if config.MustSection[tokenplugin.BootConfig](c, tokenplugin.SectionKey).EnabledOrDefault() {
		deps = append(deps, auth.Token.Port())
	}
	return deps
}

func middlewares(c *config.Config, s plugin.Scope, r Routing) []gin.HandlerFunc {
	corsCfg := config.MustSection[corsplugin.BootConfig](c, corsplugin.SectionKey).ToConfig()
	httpCfg := config.MustSection[routerplugin.BootConfig](c, routerplugin.SectionKey).ToConfig()
	rec := config.MustSection[httprecordplugin.BootConfig](c, httprecordplugin.SectionKey).ToConfig()
	tok := config.MustSection[tokenplugin.BootConfig](c, tokenplugin.SectionKey).ToConfig()
	logCfg := config.MustSection[loggerplugin.BootConfig](c, loggerplugin.SectionKey).ToConfig()
	chain := []gin.HandlerFunc{response.Middleware(r.Encoder), cors.Middleware(corsCfg), gintrace.Middleware()}
	if rec.MiddlewareEnabled {
		chain = append(chain, httprecord.Middleware(plugin.MustGet(s, records.Service), rec, plugin.MustGet(s, base.App), plugin.MustGet(s, base.Masking)))
	}
	chain = append(chain, ginlog.Middleware(logCfg.Access), handler.Recovery(), httpguard.Middleware(httpCfg))
	if tok.MiddlewareEnabled {
		if r.AnonymousPaths != nil {
			tok.SkipValidatePaths = r.AnonymousPaths
		}
		chain = append(chain, token.Middleware(plugin.MustGet(s, auth.Token), tok))
	}
	return append(chain, r.Middlewares...)
}
