// Package event 提供收件箱死信后台重投能力
//
// @author zwei
package event

import (
	"context"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/event/wire"

	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/roundrobin"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"

	yomikafka "github.com/hwwadmin/yomi-boot/component/common/kafka"
)

// InboxDlqHandler 收件箱死信后台重投处理器
type InboxDlqHandler struct {
	cfg            cfg.Runtime
	dlqRepo        *repo.InboxDlqRepo
	inboxRepo      *repo.InboxRepo
	kafkaPublisher yomikafka.Sender
}

// NewInboxDlqHandler 创建收件箱死信后台重投处理器
func NewInboxDlqHandler(
	runtime cfg.Runtime,
	dlqRepo *repo.InboxDlqRepo,
	inboxRepo *repo.InboxRepo,
	kafkaPublisher yomikafka.Sender,
) *InboxDlqHandler {
	return &InboxDlqHandler{
		cfg:            runtime,
		dlqRepo:        dlqRepo,
		inboxRepo:      inboxRepo,
		kafkaPublisher: kafkaPublisher,
	}
}

// Start 启动收件箱死信重投轮询；启动失败时返回错误
func (d *InboxDlqHandler) Start(ctx context.Context, factory distlock.DistLockFactory) error {
	return d.Schedule(roundrobin.Background(ctx), factory)
}

func (d *InboxDlqHandler) Schedule(schedule roundrobin.Schedule, factory distlock.DistLockFactory) error {
	if d == nil || d.dlqRepo == nil || d.inboxRepo == nil {
		return errors.New("event: 收件箱死信仓储未初始化")
	}
	if d.kafkaPublisher == nil {
		logger.WarnWithoutCtx("[消息队列事件]收件箱死信重投未启动：Kafka 发布者未初始化")
		return nil
	}
	if err := yomikafka.RequireBrokerAck(d.kafkaPublisher); err != nil {
		return err
	}
	name := d.cfg.RoundRobinName("MqEventInboxDlqReplay")
	if err := schedule(roundrobin.Simple(name, d.cfg.InboxDlqFrequency), d.processDlq, factory); err != nil {
		return errors.Wrap(err, "event: 启动收件箱死信重投失败(%s)", name)
	}
	logger.InfoWithoutCtx("[消息队列事件]收件箱死信重投服务名", "name", name)
	return nil
}

// processDlq 拉取到期的收件箱死信并逐条重新投递
func (d *InboxDlqHandler) processDlq(ctx context.Context) error {
	rows, err := d.dlqRepo.Fetch(ctx, d.cfg.ServiceName, d.cfg.InboxDlqSize, time.Now())
	if err != nil {
		return err
	}
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		d.processOne(ctx, &rows[i])
	}
	return nil
}

// processOne 处理单条收件箱死信：已消费则清理，未消费则重新投递
func (d *InboxDlqHandler) processOne(ctx context.Context, row *model.SysEventInboxDlq) {
	exists, err := d.inboxRepo.Exists(ctx, row.ServiceName, row.EventID)
	if err != nil {
		logger.Error(ctx, "[消息队列事件]收件箱死信重投前查询消费状态失败",
			"eventId", row.EventID, "topic", row.Topic, "error", err)
		return
	}
	if exists {
		if err := d.dlqRepo.DeleteReplayed(ctx, row.ID, row.Revision); err != nil {
			logger.Error(ctx, "[消息队列事件]收件箱死信已消费但清理失败",
				"eventId", row.EventID, "topic", row.Topic, "error", err)
		}
		return
	}

	evt := wire.Event{
		EventID: row.EventID,
		Topic:   row.Topic,
		Payload: row.Payload,
	}
	if err := d.kafkaPublisher.PublishJSON(ctx, row.Topic, row.EventID, evt); err != nil {
		now := time.Now()
		retryCount := row.RetryCount + 1
		afterTime := now.Add(d.cfg.InboxDlqFrequency)
		logger.Error(ctx, "[消息队列事件]收件箱死信重新投递失败",
			"eventId", row.EventID, "topic", row.Topic,
			"retryCount", retryCount, "error", err)
		if updated, updateErr := d.dlqRepo.UpdateRetryIfCurrent(ctx, row, now, afterTime); updateErr != nil {
			logger.Error(ctx, "[消息队列事件]收件箱死信重投次数更新失败",
				"eventId", row.EventID, "topic", row.Topic, "error", updateErr)
		} else if !updated {
			logger.Info(ctx, "[消息队列事件]死信已变化，跳过旧重投结果", "eventId", row.EventID, "revision", row.Revision)
		}
		return
	}

	// 已收到 broker 确认，允许当前版本的清理在轮询取消后限时完成。
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inboxDlqPersistTimeout)
	defer cancel()
	if err := d.dlqRepo.DeleteReplayed(persistCtx, row.ID, row.Revision); err != nil {
		logger.Error(ctx, "[消息队列事件]收件箱死信重新投递成功但清理失败",
			"eventId", row.EventID, "topic", row.Topic, "error", err)
		return
	}
	logger.Info(ctx, "[消息队列事件]收件箱死信已重新投递", "eventId", row.EventID, "topic", row.Topic)
}
