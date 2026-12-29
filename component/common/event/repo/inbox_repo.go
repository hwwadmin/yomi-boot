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
)

// listConsumedBeforeSQL 查询已过保留期、且没有被死信引用的已消费记录
const listConsumedBeforeSQL = `
SELECT i.id
FROM t_sys_event_inbox i
WHERE i.service_name = ?
  AND i.create_time <= ?
  AND i.delete_time IS NULL
  AND NOT EXISTS (
      SELECT 1
      FROM t_sys_event_inbox_dlq d
      WHERE d.service_name = i.service_name
        AND d.event_id = i.event_id
        AND d.delete_time IS NULL
  )
ORDER BY i.create_time ASC
LIMIT ?`

// InboxRepo 收件箱仓储
type InboxRepo struct {
	DB *gorm.DB
}

// NewInboxRepo 创建收件箱仓储
func NewInboxRepo(dbConn *gorm.DB) *InboxRepo {
	return &InboxRepo{DB: dbConn}
}

// Insert 插入收件箱记录
func (r *InboxRepo) Insert(ctx context.Context, row *model.SysEventInbox) error {
	if err := tx.Exec(ctx, r.DB).Create(row).Error; err != nil {
		return errors.Wrap(err, "插入收件箱记录失败")
	}
	return nil
}

// DeleteBatch 按主键批量硬删除。超过 idChunkSize 时分批执行。
// 未在事务中时，任一分片失败后已执行的分片不会回滚。
func (r *InboxRepo) DeleteBatch(ctx context.Context, ids []int64) error {
	if err := hardDeleteByIDs(ctx, r.DB, ids, &model.SysEventInbox{}); err != nil {
		return errors.Wrap(err, "批量删除收件箱记录失败")
	}
	return nil
}

// DeleteConsumedBefore 删除时再次核对保留条件，不能删除刚被死信引用的消费凭证。
func (r *InboxRepo) DeleteConsumedBefore(ctx context.Context, serviceName string, cutoff time.Time, ids []int64) (int64, error) {
	query := tx.Exec(ctx, r.DB).
		Where("service_name = ? AND create_time <= ? AND delete_time IS NULL", serviceName, cutoff).
		Where(`NOT EXISTS (
    SELECT 1 FROM t_sys_event_inbox_dlq d
    WHERE d.service_name = t_sys_event_inbox.service_name
      AND d.event_id = t_sys_event_inbox.event_id
      AND d.delete_time IS NULL
 )`)
	return deleteMatchingIDs(query, ids, &model.SysEventInbox{})
}

// Exists 判断指定服务下事件 ID 是否已存在
func (r *InboxRepo) Exists(ctx context.Context, serviceName, eventID string) (bool, error) {
	if serviceName == "" || eventID == "" {
		return false, nil
	}
	var row model.SysEventInbox
	result := tx.Exec(ctx, r.DB).Select("service_name", "event_id").
		Where("service_name = ? AND event_id = ?", serviceName, eventID).
		Limit(1).Find(&row)
	if result.Error != nil {
		return false, errors.Wrap(result.Error, "查询收件箱事件是否存在失败")
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	// 旧表的大小写不敏感匹配不能作为已消费的依据。
	if row.ServiceName != serviceName || row.EventID != eventID {
		return false, errors.New("收件箱键不完全匹配，请检查 t_sys_event_inbox 的排序规则")
	}
	return true, nil
}

// ListConsumedBefore 查询指定服务下已消费且已过保留期的收件箱记录 ID
func (r *InboxRepo) ListConsumedBefore(
	ctx context.Context,
	serviceName string,
	createdBefore time.Time,
	limit int,
) ([]int64, error) {
	if limit <= 0 {
		return nil, nil
	}
	var rows []struct {
		ID int64
	}
	err := tx.Exec(ctx, r.DB).
		Raw(listConsumedBeforeSQL, serviceName, createdBefore, limit).
		Scan(&rows).Error
	if err != nil {
		return nil, errors.Wrap(err, "查询可清理收件箱记录失败")
	}
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	return ids, nil
}
