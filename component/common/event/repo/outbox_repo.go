// Package repo 提供消息队列事件表仓储
//
// @author zwei
package repo

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/hwwadmin/yomi-boot/component/common/db"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/internal/sqlkit"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/internal/sqlmeta"
)

// outboxUpdateBatchSize 是批量全量更新的单批行数，避免单条 SQL 超过 max_allowed_packet
const outboxUpdateBatchSize = 200

// listSentSuccessBeforeSQL 查询已过保留期、且没有被死信引用的发送成功记录
const listSentSuccessBeforeSQL = `
SELECT o.id
FROM t_sys_event_outbox o
WHERE o.service_name = ?
  AND o.status = ?
  AND o.sent_time IS NOT NULL
  AND o.sent_time <= ?
  AND o.delete_time IS NULL
  AND NOT EXISTS (
      SELECT 1
      FROM t_sys_event_outbox_dlq d
      WHERE d.event_outbox_id = o.id
        AND d.delete_time IS NULL
  )
ORDER BY o.sent_time ASC
LIMIT ?`

// resetFetchedTimeoutMySQL 在库内把已超时的 FETCHED 改回 PENDING。按取走时间从早到晚，单轮不超过上限。
const resetFetchedTimeoutMySQL = `
UPDATE t_sys_event_outbox
SET status = ?, fetch_time = NULL, fetch_token = ''
WHERE service_name = ?
  AND status = ?
  AND fetch_time < ?
  AND delete_time IS NULL
ORDER BY fetch_time ASC
LIMIT ?`

// resetFetchedTimeoutPostgres 与 MySQL 同一语义。PostgreSQL 没有 UPDATE ... LIMIT，上限放在子查询里，主键不回到程序。
const resetFetchedTimeoutPostgres = `
UPDATE t_sys_event_outbox
SET status = ?, fetch_time = NULL, fetch_token = ''
WHERE id IN (
    SELECT id FROM (
        SELECT id
        FROM t_sys_event_outbox
        WHERE service_name = ?
          AND status = ?
          AND fetch_time < ?
          AND delete_time IS NULL
        ORDER BY fetch_time ASC
        LIMIT ?
    ) AS picked
) AND status = ? AND fetch_time < ? AND delete_time IS NULL`

// OutboxRepo 发件箱仓储
type OutboxRepo struct {
	DB *sql.DB
}

// NewOutboxRepo 创建发件箱仓储
func NewOutboxRepo(dbConn *sql.DB) *OutboxRepo {
	return &OutboxRepo{DB: dbConn}
}

// Insert 插入发件箱记录
func (r *OutboxRepo) Insert(ctx context.Context, row *model.SysEventOutbox) error {
	_, err := sqlkit.Insert(ctx, r.DB, &row.ID, outboxInsert+outboxTuple, outboxArgs(row)...)
	if err != nil {
		return errors.Wrap(err, "插入发件箱记录失败")
	}
	return nil
}

// InsertForPublish 仅对同一条可见业务记录认定重复，不能吞掉其他主键冲突。
func (r *OutboxRepo) InsertForPublish(ctx context.Context, row *model.SysEventOutbox, dbType enums.DbType) (duplicate bool, err error) {
	if dbType == enums.Postgres {
		n, e := sqlkit.Exec(ctx, r.DB, outboxInsert+outboxTuple+" ON CONFLICT (service_name,event_id) DO NOTHING", outboxArgs(row)...)
		if e != nil || n == 1 {
			return false, e
		}
		err = errors.New("发件箱业务键冲突但没有可见记录")
	} else {
		err = r.Insert(ctx, row)
		if err == nil || !db.IsDuplicateKey(err, dbType) {
			return false, err
		}
	}
	var service, id string
	e := sqlkit.One(ctx, r.DB,
		"SELECT service_name,event_id FROM t_sys_event_outbox WHERE service_name=? AND event_id=? AND delete_time IS NULL LIMIT 1 FOR SHARE",
		[]any{&service, &id}, row.ServiceName, row.EventID,
	)
	if e != nil {
		return false, errors.Join(err, e)
	}
	if service != row.ServiceName || id != row.EventID {
		return false, err
	}
	return true, nil
}

func (r *OutboxRepo) FetchPending(ctx context.Context, serviceName string, size int) ([]model.SysEventOutbox, error) {
	if size <= 0 {
		return nil, nil
	}
	return sqlkit.Many(ctx, r.DB,
		outboxSelect+"AND service_name=? AND status=? ORDER BY create_time LIMIT ?",
		outboxScan, serviceName, model.OutboxStatusPending, size,
	)
}

// ResetFetchedTimeout 在库内把本服务已超时的 FETCHED 记录改回 PENDING，返回实际更新行数。
// 主键不读回程序。limit 是这一轮的上限，必须大于 0。按 fetch_time 从早到晚处理。
func (r *OutboxRepo) ResetFetchedTimeout(ctx context.Context, serviceName string, timeoutBefore time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, errors.New("重置条数必须大于 0")
	}
	statement, err := resetFetchedTimeoutSQL(string(sqlmeta.Info(r.DB).Dialect))
	if err != nil {
		return 0, err
	}
	args := []any{model.OutboxStatusPending, serviceName, model.OutboxStatusFetched, timeoutBefore, limit}
	if sqlmeta.Info(r.DB).Dialect == enums.Postgres {
		// 等待行锁后，候选 ID 可能已发送成功或被重新抓取，外层也须按最新行判断。
		args = append(args, model.OutboxStatusFetched, timeoutBefore)
	}
	return sqlkit.Exec(ctx, r.DB, statement, args...)
}

func resetFetchedTimeoutSQL(dialector string) (string, error) {
	switch enums.DbType(dialector) {
	case enums.MySQL:
		return resetFetchedTimeoutMySQL, nil
	case enums.Postgres:
		return resetFetchedTimeoutPostgres, nil
	default:
		return "", errors.Newf("不支持的数据库类型: %s", dialector)
	}
}

// Update 全量更新发件箱记录
//
// 全列 upsert 会覆盖并发状态；状态迁移请使用 MarkFetchedBatch/RestorePendingBatch/MarkSentSuccess/MarkSentFail。
func (r *OutboxRepo) Update(ctx context.Context, row *model.SysEventOutbox) error {
	return r.UpdateBatch(ctx, []model.SysEventOutbox{*row})
}

// UpdateBatch 使用每批一条语句的全列 upsert。并发状态迁移请使用带令牌的条件更新。
func (r *OutboxRepo) UpdateBatch(ctx context.Context, rows []model.SysEventOutbox) error {
	if len(rows) == 0 {
		return nil
	}
	source := "incoming."
	clause := " AS incoming ON DUPLICATE KEY UPDATE "
	if sqlmeta.Info(r.DB).Dialect == enums.Postgres {
		source = "excluded."
		clause = " ON CONFLICT (id) DO UPDATE SET "
	}
	cols := []string{"service_name", "event_id", "topic", "payload", "status", "fetch_token", "fetch_time", "sent_time", "create_by", "update_time", "update_by", "delete_time", "delete_by"}
	set := make([]string, len(cols))
	for i, col := range cols {
		set[i] = col + "=" + source + col
	}
	suffix := clause + strings.Join(set, ",")
	for start := 0; start < len(rows); start += outboxUpdateBatchSize {
		batch := rows[start:min(start+outboxUpdateBatchSize, len(rows))]
		values := strings.TrimSuffix(strings.Repeat(outboxTuple+",", len(batch)), ",")
		args := make([]any, 0, 15*len(batch))
		now := time.Now()
		for i := range batch {
			batch[i].UpdateTime = now
			args = append(args, outboxArgs(&batch[i])...)
		}
		if _, err := sqlkit.Exec(ctx, r.DB, outboxInsert+values+suffix, args...); err != nil {
			return errors.Wrap(err, "批量全量更新发件箱记录失败")
		}
	}
	return nil
}

func (r *OutboxRepo) MarkFetchedBatch(ctx context.Context, ids []int64, fetchTime time.Time) ([]int64, string, error) {
	if len(ids) == 0 {
		return nil, "", nil
	}
	token := uuid.NewString()
	in := sqlkit.Placeholders(len(ids))
	n, err := sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox SET status=?,fetch_time=?,fetch_token=?,update_time=? WHERE status=? AND delete_time IS NULL AND id IN "+in,
		sqlkit.WithIDs([]any{model.OutboxStatusFetched, fetchTime, token, time.Now(), model.OutboxStatusPending}, ids)...,
	)
	if err != nil || n == 0 {
		return nil, "", err
	}
	if n == int64(len(ids)) {
		return ids, token, nil
	}
	claimed, err := sqlkit.IDs(ctx, r.DB,
		"SELECT id FROM t_sys_event_outbox WHERE status=? AND fetch_token=? AND delete_time IS NULL AND id IN "+in,
		sqlkit.WithIDs([]any{model.OutboxStatusFetched, token}, ids)...,
	)
	if err != nil {
		return nil, "", err
	}
	return claimed, token, nil
}

const claimedByToken = " WHERE status=? AND fetch_token=? AND delete_time IS NULL AND id"

func (r *OutboxRepo) BeginDelivery(ctx context.Context, id int64, token string) (string, error) {
	next := uuid.NewString()
	now := time.Now()
	n, err := sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox SET fetch_time=?,fetch_token=?,update_time=?"+claimedByToken+"=?",
		now, next, now, model.OutboxStatusFetched, token, id,
	)
	if err != nil || n == 0 {
		return "", err
	}
	return next, nil
}

func (r *OutboxRepo) MarkSentSuccess(ctx context.Context, id int64, sentTime time.Time, token string) (bool, error) {
	n, err := sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox SET status=?,sent_time=?,update_time=?"+claimedByToken+"=?",
		model.OutboxStatusSentSuccess, sentTime, time.Now(), model.OutboxStatusFetched, token, id,
	)
	return n > 0, err
}

func (r *OutboxRepo) MarkSentFail(ctx context.Context, id int64, token string) (bool, error) {
	n, err := sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox SET status=?,update_time=?"+claimedByToken+"=?",
		model.OutboxStatusSentFail, time.Now(), model.OutboxStatusFetched, token, id,
	)
	return n > 0, err
}

func (r *OutboxRepo) MarkSentSuccessFromDlq(ctx context.Context, id int64, sentTime time.Time) (bool, error) {
	n, err := sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox SET status=?,sent_time=?,update_time=? WHERE id=? AND status<>? AND delete_time IS NULL",
		model.OutboxStatusSentSuccess, sentTime, time.Now(), id, model.OutboxStatusSentSuccess,
	)
	return n > 0, err
}

func (r *OutboxRepo) RestorePendingBatch(ctx context.Context, ids []int64, token string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := sqlkit.Exec(ctx, r.DB,
		"UPDATE t_sys_event_outbox SET status=?,fetch_time=NULL,fetch_token='',update_time=?"+claimedByToken+" IN "+sqlkit.Placeholders(len(ids)),
		sqlkit.WithIDs([]any{model.OutboxStatusPending, time.Now(), model.OutboxStatusFetched, token}, ids)...,
	)
	return err
}

func (r *OutboxRepo) ListSentSuccessBefore(ctx context.Context, serviceName string, sentBefore time.Time, limit int) ([]int64, error) {
	if limit <= 0 {
		return nil, nil
	}
	return sqlkit.IDs(ctx, r.DB, listSentSuccessBeforeSQL, serviceName, model.OutboxStatusSentSuccess, sentBefore, limit)
}

func (r *OutboxRepo) FindByIDs(ctx context.Context, ids []int64) ([]model.SysEventOutbox, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > idChunkSize {
		ids = uniqueIDs(ids)
	}
	rows := make([]model.SysEventOutbox, 0, len(ids))
	err := forEachIDChunk(ids, func(chunk []int64) error {
		part, err := sqlkit.Many(ctx, r.DB,
			outboxSelect+"AND id IN "+sqlkit.Placeholders(len(chunk)),
			outboxScan, sqlkit.WithIDs(nil, chunk)...,
		)
		if err != nil {
			return err
		}
		rows = append(rows, part...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *OutboxRepo) DeleteBatch(ctx context.Context, ids []int64) error {
	_, err := deleteMatchingIDs(ctx, r.DB, ids, "DELETE FROM t_sys_event_outbox WHERE 1=1")
	return err
}

func (r *OutboxRepo) DeleteSentSuccessBefore(ctx context.Context, serviceName string, cutoff time.Time, ids []int64) (int64, error) {
	return deleteMatchingIDs(ctx, r.DB, ids,
		"DELETE FROM t_sys_event_outbox WHERE service_name=? AND status=? AND sent_time<=? AND delete_time IS NULL AND NOT EXISTS (SELECT 1 FROM t_sys_event_outbox_dlq d WHERE d.event_outbox_id=t_sys_event_outbox.id AND d.delete_time IS NULL)",
		serviceName, model.OutboxStatusSentSuccess, cutoff,
	)
}
