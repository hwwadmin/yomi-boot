// 默认配置段。

package builtin

import (
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/plugin"
	appctxplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/appctx"
	corsplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/cors"
	dbplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/db"
	eventplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/event"
	httprecordplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/httprecord"
	idempotencyplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/idempotency"
	kafkaplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/kafka"
	loggerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/logger"
	maskingplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/masking"
	ossplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/oss"
	pprofplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/pprof"
	redisplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/redis"
	redisratelimitplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/redisratelimit"
	redisstreamplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/redisstream"
	routerplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/router"
	snowflakeplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/snowflake"
	tokenplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/token"
)

// DefaultConfigs 由 HTTP 组合根传入中间件集合，配置插件无需依赖 Web 框架。
func DefaultConfigs[T any](layers plugin.Group[T]) []func() config.Section {
	return []func() config.Section{
		appctxplugin.ConfigSection,
		maskingplugin.ConfigSection,
		routerplugin.ConfigSection,
		loggerplugin.HTTPConfigSection(layers),
		dbplugin.ConfigSection,
		redisplugin.ConfigSection,
		kafkaplugin.ConfigSection,
		redisstreamplugin.ConfigSection,
		tokenplugin.ConfigSection,
		corsplugin.ConfigSection(layers),
		httprecordplugin.HTTPConfigSection(layers),
		eventplugin.ConfigSection,
		snowflakeplugin.ConfigSection,
		idempotencyplugin.ConfigSection,
		redisratelimitplugin.ConfigSection,
		ossplugin.ConfigSection,
		pprofplugin.ConfigSection,
	}
}
