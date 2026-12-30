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
	DB *sql.DB
}

// NewInboxRepo 创建收件箱仓储
func NewInboxRepo(dbConn *sql.DB) *InboxRepo {
	return &InboxRepo{DB: dbConn}
}

// Insert 插入收件箱记录
func (r *InboxRepo) Insert(ctx context.Context, row *model.SysEventInbox) error {
	if _, err := sqlkit.Insert(ctx, r.DB, &row.ID, inboxInsert+inboxTuple, inboxArgs(row)...); err != nil {
		return errors.Wrap(err, "插入收件箱记录失败")
	}
	return nil
}

// DeleteBatch 按主键批量硬删除。超过 idChunkSize 时分批执行。
// 未在事务中时，任一分片失败后已执行的分片不会回滚。
func (r *InboxRepo) DeleteBatch(ctx context.Context, ids []int64) error {
	if _, err := deleteMatchingIDs(ctx, r.DB, ids, "DELETE FROM t_sys_event_inbox WHERE 1=1"); err != nil {
		return errors.Wrap(err, "批量删除收件箱记录失败")
	}
	return nil
}

// DeleteConsumedBefore 删除时再次核对保留条件，不能删除刚被死信引用的消费凭证。
func (r *InboxRepo) DeleteConsumedBefore(ctx context.Context, serviceName string, cutoff time.Time, ids []int64) (int64, error) {
	return deleteMatchingIDs(ctx, r.DB, ids,
		"DELETE FROM t_sys_event_inbox WHERE service_name=? AND create_time<=? AND delete_time IS NULL AND NOT EXISTS (SELECT 1 FROM t_sys_event_inbox_dlq d WHERE d.service_name=t_sys_event_inbox.service_name AND d.event_id=t_sys_event_inbox.event_id AND d.delete_time IS NULL)",
		serviceName, cutoff,
	)
}

// Exists 判断指定服务下事件 ID 是否已存在
func (r *InboxRepo) Exists(ctx context.Context, serviceName, eventID string) (bool, error) {
	if serviceName == "" || eventID == "" {
		return false, nil
	}
	var row model.SysEventInbox
	err := sqlkit.One(ctx, r.DB,
		"SELECT service_name,event_id FROM t_sys_event_inbox WHERE service_name=? AND event_id=? AND delete_time IS NULL LIMIT 1",
		[]any{&row.ServiceName, &row.EventID}, serviceName, eventID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, errors.Wrap(err, "查询收件箱事件是否存在失败")
	}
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
	return sqlkit.IDs(ctx, r.DB, listConsumedBeforeSQL, serviceName, createdBefore, limit)
}
