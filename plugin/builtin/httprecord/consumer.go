package httprecordplugin

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/accesslog"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// Start 登记远端订阅或准备内存消费者。内存队列可提前接收记录，就绪后统一消费。
func (u *unit) Start(ctx context.Context, g plugin.Tasks) error {
	if u.handler == nil {
		return nil
	}
	handler := withTraceparent(u.handler)
	switch u.cfg.ProviderOrDefault() {
	case httprecord.ProviderMemory:
		cfg := httprecord.MemoryRecordConsumerConfig{Ready: g.Ready(), Workers: u.cfg.Memory.WorkersOrDefault()}
		return httprecord.StartMemoryRecordConsumer(g.Active(), u.memory, cfg, handler)
	case httprecord.ProviderKafka:
		cfg := httprecord.KafkaRecordConsumerConfig{MaxRetries: u.cfg.Consumer.MaxRetry}
		retries := cfg.MaxRetriesOrDefault()
		return u.kafka.Subscribe(ctx, g, httprecord.KafkaConsumerID, kafka.ConsumerConfig{
			Topics: []string{u.cfg.KafkaTopicOrDefault()}, GroupID: u.group, MaxHandlerRetries: &retries,
		}, httprecord.KafkaHandler(handler))
	default:
		start := strings.TrimSpace(u.cfg.Consumer.StreamStart)
		if start == "" {
			start = "0"
		}
		return u.stream.Subscribe(ctx, g, httprecord.RedisStreamConsumerID, redisstream.GroupConfig{
			Stream: u.cfg.StreamOrDefault(), Group: u.group, Consumer: u.consumer, Start: start,
		}, httprecord.RedisStreamHandler(handler))
	}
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
