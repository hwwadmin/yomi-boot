// Package repo 提供消息队列事件表仓储
//
// @author zwei
package repo

import (
	"context"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/core/errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// InboxDlqRepo 收件箱死信仓储
type InboxDlqRepo struct {
	DB *gorm.DB
}

// NewInboxDlqRepo 创建收件箱死信仓储
func NewInboxDlqRepo(dbConn *gorm.DB) *InboxDlqRepo {
	return &InboxDlqRepo{DB: dbConn}
}

// Insert 同一事件保留首条内容并递增版本，已软删除的记录按本次失败恢复。
// MySQL 的 ON DUPLICATE KEY 不区分主键和业务唯一键。按业务键锁定后再写，
// 首次插入发生其他冲突时返回错误，交由消费者重试，不确认未落库的消息。
func (r *InboxDlqRepo) Insert(ctx context.Context, row *model.SysEventInboxDlq) error {
	err := tx.Exec(ctx, r.DB).Transaction(func(db *gorm.DB) error {
		var current model.SysEventInboxDlq
		found := db.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "service_name", "event_id", "delete_time").
			Where("service_name = ? AND event_id = ?", row.ServiceName, row.EventID).
			Limit(1).Find(&current)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			created := db.Create(row)
			if created.Error != nil {
				return created.Error
			}
			if created.RowsAffected != 1 {
				return errors.New("未成功写入收件箱死信")
			}
			return nil
		}
		if current.ServiceName != row.ServiceName || current.EventID != row.EventID {
			return errors.New("死信键不完全匹配，请检查 t_sys_event_inbox_dlq 的排序规则")
		}

		changes := map[string]any{"revision": gorm.Expr("revision + 1")}
		if current.DeleteTime.Valid {
			changes["delete_time"] = nil
			changes["delete_by"] = nil
			changes["topic"] = row.Topic
			changes["payload"] = row.Payload
			changes["error_msg"] = row.ErrorMsg
			changes["retry_count"] = row.RetryCount
			changes["retry_last_time"] = row.RetryLastTime
			changes["retry_after_time"] = row.RetryAfterTime
		}
		updated := db.Unscoped().Model(&model.SysEventInboxDlq{}).Where("id = ?", current.ID).Updates(changes)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return errors.New("未成功更新收件箱死信")
		}
		return nil
	})
	if err != nil {
		return errors.Wrap(err, "插入收件箱死信记录失败")
	}
	return nil
}

// Fetch 获取已到重投时间的收件箱死信记录
func (r *InboxDlqRepo) Fetch(ctx context.Context, serviceName string, size int, now time.Time) ([]model.SysEventInboxDlq, error) {
	if size <= 0 {
		return nil, nil
	}
	var rows []model.SysEventInboxDlq
	err := tx.Exec(ctx, r.DB).
		Model(&model.SysEventInboxDlq{}).
		Where("service_name = ? AND (retry_after_time IS NULL OR retry_after_time <= ?)", serviceName, now).
		Order("create_time ASC").
		Limit(size).
		Find(&rows).Error
	if err != nil {
		return nil, errors.Wrap(err, "查询收件箱死信记录失败")
	}
	return rows, nil
}

// UpdateRetryIfCurrent 仅在重投期间未重新入队、也未被其他重试更新时写回。
func (r *InboxDlqRepo) UpdateRetryIfCurrent(ctx context.Context, row *model.SysEventInboxDlq, lastTime, afterTime time.Time) (bool, error) {
	query := tx.Exec(ctx, r.DB).Where("revision = ? AND retry_count = ?", row.Revision, row.RetryCount)
	return updateInboxRetry(query, row.ID, row.RetryCount+1, lastTime, afterTime)
}

// UpdateRetry 保留旧接口。无快照时只能递增首版记录的计数，不能覆盖重新入队的版本。
// Deprecated: 后台重投使用 UpdateRetryIfCurrent 并检查是否实际更新。
func (r *InboxDlqRepo) UpdateRetry(
	ctx context.Context,
	id int64,
	retryCount int,
	lastTime time.Time,
	afterTime time.Time,
) error {
	query := tx.Exec(ctx, r.DB).Where("revision = 0 AND retry_count < ?", retryCount)
	_, err := updateInboxRetry(query, id, retryCount, lastTime, afterTime)
	return err
}

func updateInboxRetry(query *gorm.DB, id int64, retryCount int, lastTime, afterTime time.Time) (bool, error) {
	result := query.
		Model(&model.SysEventInboxDlq{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"retry_count":      retryCount,
			"retry_last_time":  lastTime,
			"retry_after_time": afterTime,
		})
	if result.Error != nil {
		return false, errors.Wrap(result.Error, "更新收件箱死信重投记录失败")
	}
	return result.RowsAffected == 1, nil
}

// Delete 硬删除收件箱死信记录
func (r *InboxDlqRepo) Delete(ctx context.Context, id int64) error {
	if err := tx.Exec(ctx, r.DB).Unscoped().Where("id = ?", id).Delete(&model.SysEventInboxDlq{}).Error; err != nil {
		return errors.Wrap(err, "删除收件箱死信记录失败")
	}
	return nil
}

// DeleteReplayed 只清理本轮重投的版本。发送期间再次入死信的记录留给下一轮。
func (r *InboxDlqRepo) DeleteReplayed(ctx context.Context, id, revision int64) error {
	if err := tx.Exec(ctx, r.DB).Unscoped().Where("id = ? AND revision = ?", id, revision).Delete(&model.SysEventInboxDlq{}).Error; err != nil {
		return errors.Wrap(err, "清理已重投的收件箱死信失败")
	}
	return nil
}
