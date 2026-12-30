// Package repo 提供消息队列事件表仓储
//
// @author zwei
package repo

import (
	"context"
	"database/sql"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/internal/sqlkit"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

// InboxDlqRepo 收件箱死信仓储
type InboxDlqRepo struct {
	DB *sql.DB
}

// NewInboxDlqRepo 创建收件箱死信仓储
func NewInboxDlqRepo(dbConn *sql.DB) *InboxDlqRepo {
	return &InboxDlqRepo{DB: dbConn}
}

// Insert 同一事件保留首条内容并递增版本，已软删除的记录按本次失败恢复。
// MySQL 的 ON DUPLICATE KEY 不区分主键和业务唯一键。按业务键锁定后再写，
// 首次插入发生其他冲突时返回错误，交由消费者重试，不确认未落库的消息。
func (r *InboxDlqRepo) Insert(ctx context.Context, row *model.SysEventInboxDlq) error {
	err := tx.NewLocalRunner(r.DB).Run(ctx, func(ctx context.Context) error {
		var current model.SysEventInboxDlq
		err := sqlkit.One(ctx, r.DB,
			"SELECT id,service_name,event_id,delete_time FROM t_sys_event_inbox_dlq WHERE service_name=? AND event_id=? LIMIT 1 FOR UPDATE",
			[]any{&current.ID, &current.ServiceName, &current.EventID, &current.DeleteTime}, row.ServiceName, row.EventID,
		)
		if errors.Is(err, sql.ErrNoRows) {
			n, err := sqlkit.Exec(ctx, r.DB, inboxDlqInsert+inboxDlqTuple, inboxDlqArgs(row)...)
			if err != nil {
				return err
			}
			if n != 1 {
				return errors.New("未成功写入收件箱死信")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if current.ServiceName != row.ServiceName || current.EventID != row.EventID {
			return errors.New("死信键不完全匹配，请检查 t_sys_event_inbox_dlq 的排序规则")
		}
		q := "UPDATE t_sys_event_inbox_dlq SET revision=revision+1,update_time=?"
		args := []any{time.Now()}
		if current.DeleteTime != nil {
			q += ",delete_time=NULL,delete_by=NULL,topic=?,payload=?,error_msg=?,retry_count=?,retry_last_time=?,retry_after_time=?"
			args = append(args, row.Topic, row.Payload, row.ErrorMsg, row.RetryCount, row.RetryLastTime, row.RetryAfterTime)
		}
		n, err := sqlkit.Exec(ctx, r.DB, q+" WHERE id=?", append(args, current.ID)...)
		if err != nil {
			return err
		}
		if n != 1 {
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
	return sqlkit.Many(ctx, r.DB,
		inboxDlqSelect+"AND service_name=? AND (retry_after_time IS NULL OR retry_after_time<=?) ORDER BY create_time ASC LIMIT ?",
		inboxDlqScan, serviceName, now, size,
	)
}

// UpdateRetryIfCurrent 仅在重投期间未重新入队、也未被其他重试更新时写回。
func (r *InboxDlqRepo) UpdateRetryIfCurrent(ctx context.Context, row *model.SysEventInboxDlq, lastTime, afterTime time.Time) (bool, error) {
	n, err := sqlkit.Exec(ctx, r.DB,
		updateInboxRetry+" AND revision=? AND retry_count=?",
		row.RetryCount+1, lastTime, afterTime, time.Now(), row.ID, row.Revision, row.RetryCount,
	)
	return n == 1, err
}

const updateInboxRetry = "UPDATE t_sys_event_inbox_dlq SET retry_count=?,retry_last_time=?,retry_after_time=?,update_time=? WHERE id=? AND delete_time IS NULL"

func (r *InboxDlqRepo) UpdateRetry(ctx context.Context, id int64, retryCount int, lastTime, afterTime time.Time) error {
	_, err := sqlkit.Exec(ctx, r.DB,
		updateInboxRetry+" AND revision=0 AND retry_count<?",
		retryCount, lastTime, afterTime, time.Now(), id, retryCount,
	)
	return err
}

func (r *InboxDlqRepo) Delete(ctx context.Context, id int64) error {
	_, err := sqlkit.Exec(ctx, r.DB, "DELETE FROM t_sys_event_inbox_dlq WHERE id=?", id)
	return err
}

func (r *InboxDlqRepo) DeleteReplayed(ctx context.Context, id, revision int64) error {
	_, err := sqlkit.Exec(ctx, r.DB, "DELETE FROM t_sys_event_inbox_dlq WHERE id=? AND revision=?", id, revision)
	return err
}
