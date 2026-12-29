// 内置插件启动顺序。

package builtin

import (
	"github.com/hwwadmin/yomi-boot/plugin"
	appctxplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/appctx"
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
	snowflakeplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/snowflake"
	tokenplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/token"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
)

// Definitions 标准基础设施清单。资源依赖由能力声明决定，日志在其他资源释放后关闭。
func Definitions() []plugin.Definition {
	defs := []plugin.Definition{
		appctxplugin.Definition(),
		appctxplugin.LocationDefinition(),
		maskingplugin.Definition(),
		loggerplugin.Definition(),
	}
	for _, d := range []plugin.Definition{
		pprofplugin.Definition(),
		dbplugin.Definition(),
		redisplugin.ClientDefinition(),
		redisplugin.ServiceDefinition(),
		redisplugin.LockDefinition(),
		redisratelimitplugin.Definition(),
		kafkaplugin.PublisherDefinition(),
		kafkaplugin.EventTransportDefinition(),
		kafkaplugin.ConsumerDefinition(),
		redisstreamplugin.PublisherDefinition(),
		redisstreamplugin.ConsumerDefinition(),
		snowflakeplugin.Definition(),
		ossplugin.Definition(),
		dbplugin.TxDefinition(),
		idempotencyplugin.Definition(),
		tokenplugin.Definition(),
		httprecordplugin.Definition(),
		eventplugin.PublisherDefinition(),
		eventplugin.ReceiverDefinition(),
		eventplugin.SchedulerDefinition(),
	} {
		d.Context = []plugin.Key[plugin.ContextBinder]{base.Log}
		defs = append(defs, d)
	}
	return defs
}
