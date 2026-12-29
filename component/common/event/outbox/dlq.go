// Package outbox 提供发件箱后台抓取与发送能力
//
// @author zwei
package outbox

import (
	"context"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/event/wire"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/roundrobin"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"

	yomikafka "github.com/hwwadmin/yomi-boot/component/common/kafka"
)

const (
	dlqExhaustedErrorPrefix = "[EXHAUSTED] "
	dlqErrorMessageLimit    = 4000
	dlqErrorMessageSuffix   = "...[truncated]"
)

// DlqHandler 发件箱死信处理器
type DlqHandler struct {
	cfg            cfg.Runtime
	outboxRepo     *repo.OutboxRepo
	dlqRepo        *repo.OutboxDlqRepo
	kafkaPublisher yomikafka.Sender
	txExecutor     tx.Executor
	idGen          snowflake.Generator
}

// NewDlqHandler 创建死信处理器
func NewDlqHandler(
	runtime cfg.Runtime,
	outboxRepo *repo.OutboxRepo,
	dlqRepo *repo.OutboxDlqRepo,
	kafkaPublisher yomikafka.Sender,
	txExecutor tx.Executor,
	idGen snowflake.Generator,
) *DlqHandler {
	return &DlqHandler{
		cfg:            runtime,
		outboxRepo:     outboxRepo,
		dlqRepo:        dlqRepo,
		kafkaPublisher: kafkaPublisher,
		txExecutor:     txExecutor,
		idGen:          idGen,
	}
}

// Enqueue 将失败事件写入 DLQ
func (d *DlqHandler) Enqueue(ctx context.Context, row model.SysEventOutbox, cause error) error {
	id, err := d.idGen.NextID()
	if err != nil {
		return err
	}
	dlq := &model.SysEventOutboxDlq{
		ID:            id,
		ServiceName:   row.ServiceName,
		EventOutboxID: row.ID,
		ErrorMsg:      coreErrorMessage(cause),
	}
	return d.dlqRepo.Insert(ctx, dlq)
}

// ResetRetryCountInTimeRange 将指定创建时间范围内的 DLQ 重试计数清零，供人工恢复后重新进入重试
func (d *DlqHandler) ResetRetryCountInTimeRange(ctx context.Context, from, to time.Time) (int64, error) {
	affected, err := d.dlqRepo.ResetRetryCountInTimeRange(ctx, d.cfg.ServiceName, from, to)
	if err != nil {
		return 0, err
	}
	logger.Info(ctx, "[消息队列事件]DLQ 重试计数已人工重置",
		"serviceName", d.cfg.ServiceName,
		"from", from,
		"to", to,
		"affected", affected)
	return affected, nil
}

// Start 启动 DLQ 重试轮询；启动失败时返回错误
func (d *DlqHandler) Start(ctx context.Context, factory distlock.DistLockFactory) error {
	return d.Schedule(roundrobin.Background(ctx), factory)
}

func (d *DlqHandler) Schedule(schedule roundrobin.Schedule, factory distlock.DistLockFactory) error {
	if err := yomikafka.RequireBrokerAck(d.kafkaPublisher); err != nil {
		return err
	}
	name := d.cfg.RoundRobinName("MqEventPublisherDlq")
	if err := schedule(roundrobin.Simple(name, d.cfg.OutboxDlqFrequency), d.processDlq, factory); err != nil {
		return errors.Wrap(err, "event: 启动发件箱死信队列处理器失败(%s)", name)
	}
	logger.InfoWithoutCtx("[消息队列事件]死信队列服务名", "name", name)
	return nil
}

// processDlq 从 DLQ 拉取待重试记录并逐一处理
func (d *DlqHandler) processDlq(ctx context.Context) error {
	entries, err := d.dlqRepo.Fetch(ctx, d.cfg.ServiceName, d.cfg.OutboxDlqSize, d.cfg.OutboxDlqMaxRetry, time.Now())
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.EventOutboxID)
	}
	outboxes, err := d.outboxRepo.FindByIDs(ctx, ids)
	if err != nil {
		return err
	}
	outboxMap := make(map[int64]model.SysEventOutbox, len(outboxes))
	for _, row := range outboxes {
		outboxMap[row.ID] = row
	}

	for _, dlq := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		d.processOne(ctx, dlq, outboxMap[dlq.EventOutboxID])
	}
	return nil
}

// processOne 处理单条 DLQ 记录，根据发件箱状态决定重试推送或清理
func (d *DlqHandler) processOne(ctx context.Context, dlq model.SysEventOutboxDlq, outbox model.SysEventOutbox) {
	now := time.Now()
	if outbox.ID == 0 {
		if err := d.dlqRepo.Delete(ctx, dlq.ID); err != nil {
			logger.Error(ctx, "[消息队列事件]DLQ 清理孤立记录失败", "dlqId", dlq.ID, "error", err)
		}
		return
	}
	if outbox.Status == model.OutboxStatusSentSuccess {
		if err := d.dlqRepo.Delete(ctx, dlq.ID); err != nil {
			logger.Error(ctx, "[消息队列事件]DLQ 清理已成功事件记录失败",
				"eventId", outbox.EventID, "topic", outbox.Topic, "error", err)
		}
		return
	}

	if dlq.RetryCount >= d.cfg.OutboxDlqMaxRetry {
		return
	}

	evt := wire.Event{
		EventID: outbox.EventID,
		Topic:   outbox.Topic,
		Payload: outbox.Payload,
	}
	if err := d.kafkaPublisher.PublishJSON(ctx, outbox.Topic, outbox.EventID, evt); err != nil {
		logger.Error(ctx, "[消息队列事件]DLQ 消息推送失败",
			"eventId", outbox.EventID, "eventOutboxId", dlq.EventOutboxID, "topic", outbox.Topic, "error", err)
		dlq.RetryCount++
		dlq.RetryLastTime = &now
		retryAfter := now.Add(dlqRetryDelay(dlq.RetryCount))
		dlq.RetryAfterTime = &retryAfter
		if dlq.RetryCount >= d.cfg.OutboxDlqMaxRetry {
			dlq.ErrorMsg = dlqExhaustedErrorMsg(dlq.ErrorMsg)
			logger.Error(ctx, "[消息队列事件]DLQ 消息重试次数已超限，已停止重试",
				"eventId", outbox.EventID,
				"eventOutboxId", dlq.EventOutboxID,
				"topic", outbox.Topic,
				"retryCount", dlq.RetryCount,
				"dlqMaxRetry", d.cfg.OutboxDlqMaxRetry,
				"error", err)
		}
		if updateErr := d.dlqRepo.UpdateRetry(ctx, &dlq, dlq.RetryCount-1); updateErr != nil {
			logger.Error(ctx, "[消息队列事件]DLQ 重试计数更新失败",
				"eventId", outbox.EventID, "error", updateErr)
		}
		return
	}

	logger.Info(ctx, "[消息队列事件]DLQ 消息推送成功", "eventId", outbox.EventID, "topic", outbox.Topic)
	// 首次回写与补偿都在事务中完成，共享独立于停机信号的时间预算。
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistGraceTimeout)
	defer cancel()
	if !d.markSentSuccessAndClearDlqWithRetry(persistCtx, &outbox, &dlq, time.Now()) {
		logger.Error(ctx, "[消息队列事件]DLQ 消息已发送成功但状态或 DLQ 清理仍未完成，请尽快人工核查，避免重复发送",
			"eventId", outbox.EventID, "topic", outbox.Topic)
	}
}

// markSentSuccessAndClearDlqWithRetry 重试标记发件箱为发送成功并清理 DLQ 记录
func (d *DlqHandler) markSentSuccessAndClearDlqWithRetry(
	ctx context.Context,
	outbox *model.SysEventOutbox,
	dlq *model.SysEventOutboxDlq,
	sentTime time.Time,
) bool {
	for retry := 0; retry <= sentSuccessPersistRetryTimes; retry++ {
		err := d.txExecutor.Run(ctx, func(txCtx context.Context) error {
			return d.dlqRepo.DeleteWithOutboxSuccess(txCtx, outbox, dlq, sentTime, d.outboxRepo)
		})
		if err == nil {
			return true
		}
		logger.Error(ctx, "[消息队列事件]DLQ 消息发送成功后的状态回写失败",
			"retry", retry, "eventId", outbox.EventID, "topic", outbox.Topic, "error", err)
		if retry < sentSuccessPersistRetryTimes {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(sentSuccessPersistRetryInterval):
			}
		}
	}
	return false
}

// coreErrorMessage 提取错误信息字符串，nil 时返回空字符串
func coreErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	return truncateErrorMessage(err.Error())
}

// truncateErrorMessage 截断过长的错误信息，避免超过 error_msg 的 text 列上限
func truncateErrorMessage(message string) string {
	runes := []rune(message)
	if len(runes) <= dlqErrorMessageLimit {
		return message
	}
	return string(runes[:dlqErrorMessageLimit]) + dlqErrorMessageSuffix
}

// dlqExhaustedErrorMsg 为已耗尽重试次数的错误信息追加标记前缀
func dlqExhaustedErrorMsg(original string) string {
	if strings.HasPrefix(original, dlqExhaustedErrorPrefix) {
		return original
	}
	if original == "" {
		return dlqExhaustedErrorPrefix + "已达最大重试次数"
	}
	return dlqExhaustedErrorPrefix + "已达最大重试次数，" + original
}
