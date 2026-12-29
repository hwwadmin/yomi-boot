package kafka

import "github.com/hwwadmin/yomi-boot/component/core/errors"

var (
	// ErrConsumerManagerClosed 管理器已开始关闭，不再接受新消费者。
	ErrConsumerManagerClosed = errors.NewNoStack("kafka: 消费者管理器已关闭")

	// ErrBrokerAckRequired 可靠投递必须等待 broker 确认。
	ErrBrokerAckRequired = errors.NewNoStack("kafka: 事件投递需要 broker 确认，请配置 required_acks=-1 或 1，且发布者须实现 WaitsForAck() bool")

	// ErrTopicNotFound topic 不存在（DescribeTopic / DeleteTopic）
	ErrTopicNotFound = errors.NewNoStack("kafka: topic 不存在")

	// ErrTopicAlreadyExists topic 已存在（CreateTopic）
	ErrTopicAlreadyExists = errors.NewNoStack("kafka: topic 已存在")
)
