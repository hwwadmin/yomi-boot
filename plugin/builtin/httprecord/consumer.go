package httprecordplugin

import (
	"context"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
)

// Subscription 用于在 Init 绑定订阅所需的值，不保留 Scope。
type Subscription struct {
	AppName string
	Group   string
	Handler accesslog.Handler
}

// Subscriber 只依赖订阅端、业务回调及应用名。
func Subscriber[T any](key plugin.Key[T], cfg httprecord.ConsumerConfig, bind func(T, Subscription) plugin.StartFunc) plugin.Spec {
	return plugin.JobSpec([]plugin.Port{key.Port(), records.Handler.Port(), base.App.Port()}, func(s plugin.Scope) plugin.StartFunc {
		name := plugin.MustGet(s, base.App).Name()
		return bind(plugin.MustGet(s, key), Subscription{
			AppName: name,
			Group:   resolveConsumerGroupID(cfg.GroupID, name),
			Handler: withTraceparent(plugin.MustGet(s, records.Handler)),
		})
	})
}

// withTraceparent 把记录中的 TraceParent 注入消费上下文，便于业务日志串联链路
func withTraceparent(handler accesslog.Handler) accesslog.Handler {
	return func(ctx context.Context, record *accesslog.Record) accesslog.Result {
		if record != nil && record.TraceParent != "" {
			ctx = traceid.ContextWithTraceparent(ctx, record.TraceParent)
		}
		return handler(ctx, record)
	}
}

// resolveConsumerGroupID 返回消费组：显式配置优先，未配置按 应用名-httprecord 派生
func resolveConsumerGroupID(configured, appName string) string {
	if groupID := strings.TrimSpace(configured); groupID != "" {
		return groupID
	}
	if name := strings.TrimSpace(appName); name != "" {
		return name + "-httprecord"
	}
	return "httprecord"
}
