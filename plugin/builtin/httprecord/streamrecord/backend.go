// Package streamrecord 通过 Redis Stream 发布和消费访问记录。
package streamrecord

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/httprecord/streamadapter"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/plugin"
	httprecordplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/httprecord"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

func Backend() httprecordplugin.Backend {
	return httprecordplugin.Backend{Provider: httprecord.ProviderRedisStream, Publisher: publisher, Consumer: consumer}
}

func publisher(cfg httprecord.Config) (plugin.Spec, error) {
	return plugin.Value(records.Service, []plugin.Port{stream.Publish.Port()}, func(_ context.Context, s plugin.Scope) (accesslog.Service, error) {
		return streamadapter.NewRedisStreamHttpRecordService(plugin.MustGet(s, stream.Publish), cfg.StreamOrDefault()), nil
	}, nil), nil
}

func consumer(cfg httprecord.Config) (plugin.Spec, error) {
	start, err := httprecord.StreamStart(cfg.Consumer.StreamStart)
	if err != nil {
		return plugin.Spec{}, err
	}
	return httprecordplugin.Subscriber(stream.Consumers, cfg.Consumer, func(sub redisstream.Subscriptions, s httprecordplugin.Subscription) plugin.StartFunc {
		name := redisConsumerName(s.AppName)
		return func(ctx context.Context, g plugin.Tasks) error {
			return sub.Subscribe(ctx, g, streamadapter.RedisStreamConsumerID, redisstream.GroupConfig{
				Stream: cfg.StreamOrDefault(), Group: s.Group, Consumer: name, Start: start,
			}, streamadapter.RedisStreamHandler(s.Handler))
		}
	}), nil
}

// redisConsumerName 生成同组内唯一的消费者名：应用名-主机名-进程号
func redisConsumerName(appName string) string {
	name := strings.TrimSpace(appName)
	if name == "" {
		name = "httprecord"
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	return fmt.Sprintf("%s-%s-%d", name, host, os.Getpid())
}
