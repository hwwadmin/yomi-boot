// Package event 提供发件箱事件发布能力
//
// @author zwei
package event

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
)

// Publisher 发件箱事件发布器
type Publisher struct {
	repo   *repo.OutboxRepo
	cfg    cfg.Runtime
	idGen  snowflake.Generator
	dbType enums.DbType
}

// NewPublisher 创建发件箱事件发布器
func NewPublisher(
	outboxRepo *repo.OutboxRepo,
	runtime cfg.Runtime,
	idGen snowflake.Generator,
	dbType enums.DbType,
) *Publisher {
	return &Publisher{
		repo:   outboxRepo,
		cfg:    runtime,
		idGen:  idGen,
		dbType: dbType,
	}
}

// Publish 在已有事务中要求仓储参与同一数据源的事务。裸上下文允许独立发布。
// 需要保证业务与事件原子提交时使用 PublishInTx。
// evt.EventID 必须全局唯一（建议使用雪花 ID）；同一 service 下重复发布会返回 ErrDuplicatePublish。
func (p *Publisher) Publish(ctx context.Context, evt Event) error {
	if tx.HasBinding(ctx) {
		return p.PublishInTx(ctx, evt)
	}
	return p.publish(ctx, evt)
}

// PublishInTx 仅在发件箱根句柄已绑定真实事务时发布，缺少或错配事务均拒绝写入。
func (p *Publisher) PublishInTx(ctx context.Context, evt Event) error {
	if bound, ok := tx.FromContext(ctx, p.repo.DB); !ok || !tx.IsTransaction(bound) {
		return ErrTransactionMismatch
	}
	return p.publish(ctx, evt)
}

func (p *Publisher) publish(ctx context.Context, evt Event) error {
	if evt.EventID == "" || evt.Topic == "" ||
		columnTooLong(evt.EventID, maxEventIDLen) ||
		columnTooLong(evt.Topic, maxTopicLen) {
		return errors.Sentinel(ErrEventInvalid)
	}

	id, err := p.idGen.NextID()
	if err != nil {
		return err
	}
	row := &model.SysEventOutbox{
		ID:          id,
		ServiceName: p.cfg.ServiceName,
		EventID:     evt.EventID,
		Topic:       evt.Topic,
		Payload:     evt.Payload,
		Status:      model.OutboxStatusPending,
	}
	duplicate, err := p.repo.InsertForPublish(ctx, row, p.dbType)
	if err != nil {
		return err
	}
	if duplicate {
		return errors.Wrap(ErrDuplicatePublish, "serviceName=%s eventId=%s", p.cfg.ServiceName, evt.EventID)
	}

	logger.Info(ctx, "[消息队列事件]发布持久化成功", "eventId", evt.EventID, "topic", evt.Topic)
	return nil
}
