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

// Insert 插入收件箱死信记录；同一事件保留首条内容并递增版本，令在途重投的删除条件失效
func (r *InboxDlqRepo) Insert(ctx context.Context, row *model.SysEventInboxDlq) error {
	if err := tx.Exec(ctx, r.DB).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "service_name"}, {Name: "event_id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"revision": gorm.Expr("t_sys_event_inbox_dlq.revision + 1"),
			}),
		}).
		Create(row).Error; err != nil {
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

// UpdateRetry 更新收件箱死信的重投次数与下次可重投时间
func (r *InboxDlqRepo) UpdateRetry(
	ctx context.Context,
	id int64,
	retryCount int,
	lastTime time.Time,
	afterTime time.Time,
) error {
	err := tx.Exec(ctx, r.DB).
		Model(&model.SysEventInboxDlq{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"retry_count":      retryCount,
			"retry_last_time":  lastTime,
			"retry_after_time": afterTime,
		}).Error
	if err != nil {
		return errors.Wrap(err, "更新收件箱死信重投记录失败")
	}
	return nil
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
