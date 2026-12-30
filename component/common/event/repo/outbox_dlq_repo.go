// Package repo 提供消息队列事件表仓储
//
// @author zwei
package repo

import (
	"context"
	"database/sql"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/internal/sqlkit"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

// OutboxDlqRepo 发件箱死信仓储
type OutboxDlqRepo struct {
	DB *sql.DB
}

// NewOutboxDlqRepo 创建发件箱死信仓储
func NewOutboxDlqRepo(dbConn *sql.DB) *OutboxDlqRepo {
	return &OutboxDlqRepo{DB: dbConn}
}

// Insert 插入死信记录
func (r *OutboxDlqRepo) Insert(ctx context.Context, row *model.SysEventOutboxDlq) error {
	_, err := sqlkit.Insert(ctx, r.DB, &row.ID, outboxDlqInsert+outboxDlqTuple, outboxDlqArgs(row)...)
	return err
}

// Fetch 获取退避结束且未耗尽重试次数的死信。
func (r *OutboxDlqRepo) Fetch(ctx context.Context, serviceName string, size, maxRetry int, now time.Time) ([]model.SysEventOutboxDlq, error) {
	if maxRetry <= 0 || size <= 0 {
		return nil, nil
	}
	return sqlkit.Many(ctx, r.DB,
		outboxDlqSelect+"AND service_name=? AND retry_count<? AND (retry_after_time IS NULL OR retry_after_time<=?) ORDER BY COALESCE(retry_after_time,create_time),create_time LIMIT ?",
		outboxDlqScan, serviceName, maxRetry, now, size,
	)
}

func (r *OutboxDlqRepo) Update(ctx context.Context, row *model.SysEventOutboxDlq) error {
	row.UpdateTime = time.Now()
	_, err := sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox_dlq SET service_name=?,event_outbox_id=?,error_msg=?,retry_count=?,retry_last_time=?,retry_after_time=?,create_time=?,create_by=?,update_time=?,update_by=?,delete_time=?,delete_by=? WHERE id=? AND delete_time IS NULL",
		append(outboxDlqArgs(row)[1:], row.ID)...,
	)
	return err
}

func (r *OutboxDlqRepo) UpdateRetry(ctx context.Context, row *model.SysEventOutboxDlq, previous int) error {
	_, err := sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox_dlq SET retry_count=?,retry_last_time=?,retry_after_time=?,error_msg=?,update_time=? WHERE id=? AND retry_count=? AND delete_time IS NULL",
		row.RetryCount, row.RetryLastTime, row.RetryAfterTime, row.ErrorMsg, time.Now(), row.ID, previous,
	)
	return err
}

func (r *OutboxDlqRepo) Delete(ctx context.Context, id int64) error {
	_, err := sqlkit.Exec(ctx, r.DB, "DELETE FROM t_sys_event_outbox_dlq WHERE id=?", id)
	return err
}

// DeleteWithOutboxSuccess 事务内更新发件箱成功并删除死信
func (r *OutboxDlqRepo) DeleteWithOutboxSuccess(
	ctx context.Context,
	outbox *model.SysEventOutbox,
	dlq *model.SysEventOutboxDlq,
	sentTime time.Time,
	outboxRepo *OutboxRepo,
) error {
	outbox.Status = model.OutboxStatusSentSuccess
	outbox.SentTime = &sentTime
	if _, err := outboxRepo.MarkSentSuccessFromDlq(ctx, outbox.ID, sentTime); err != nil {
		return err
	}
	return r.Delete(ctx, dlq.ID)
}

// ResetRetryCountInTimeRange 将指定创建时间范围内的死信重试计数清零（供人工恢复）
func (r *OutboxDlqRepo) ResetRetryCountInTimeRange(
	ctx context.Context,
	serviceName string,
	from time.Time,
	to time.Time,
) (int64, error) {
	if to.Before(from) {
		return 0, errors.New("重置 DLQ 重试计数时结束时间不能早于开始时间")
	}
	return sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox_dlq SET retry_count=0,retry_last_time=NULL,retry_after_time=NULL,update_time=? WHERE service_name=? AND create_time>=? AND create_time<=? AND delete_time IS NULL",
		time.Now(), serviceName, from, to,
	)
}
