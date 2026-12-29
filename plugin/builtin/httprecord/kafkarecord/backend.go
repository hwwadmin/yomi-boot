// Package kafkarecord 通过 Kafka 发布和消费访问记录。
package kafkarecord

import (
	"context"
	"errors"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/httprecord/kafkaadapter"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/plugin"
	httprecordplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/httprecord"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
)

func Backend() httprecordplugin.Backend {
	return httprecordplugin.Backend{Provider: httprecord.ProviderKafka, Publisher: publisher, Consumer: consumer}
}

func publisher(cfg httprecord.Config) (plugin.Spec, error) {
	return plugin.Value(records.Service, []plugin.Port{broker.Publish.Port()}, func(_ context.Context, s plugin.Scope) (accesslog.Service, error) {
		return kafkaadapter.NewKafkaHttpRecordService(plugin.MustGet(s, broker.Publish), cfg.KafkaTopicOrDefault()), nil
	}, nil), nil
}

func consumer(cfg httprecord.Config) (plugin.Spec, error) {
	if n := cfg.Consumer.MaxRetry; n != nil && *n < 0 {
		return plugin.Spec{}, errors.New("http_record.consumer.max_retry 不能小于 0")
	}
	return httprecordplugin.Subscriber(broker.Consumers, cfg.Consumer, func(sub kafka.Subscriptions, s httprecordplugin.Subscription) plugin.StartFunc {
		retries := (kafkaadapter.KafkaRecordConsumerConfig{MaxRetries: cfg.Consumer.MaxRetry}).MaxRetriesOrDefault()
		return func(ctx context.Context, g plugin.Tasks) error {
			return sub.Subscribe(ctx, g, kafkaadapter.KafkaConsumerID, kafka.ConsumerConfig{
				Topics: []string{cfg.KafkaTopicOrDefault()}, GroupID: s.Group, MaxHandlerRetries: &retries,
			}, kafkaadapter.KafkaHandler(s.Handler))
		}
	}), nil
}
