// Package idempotency 提供 t_sys_biz 幂等表仓储
//
// @author zwei
package idempotency

import (
	"context"
	"database/sql"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db"
	"github.com/hwwadmin/yomi-boot/component/common/internal/sqlkit"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/internal/sqlmeta"
)

// Repository 提供 t_sys_biz 表访问
type Repository struct {
	DB *sql.DB
}

// NewRepository 创建仓储
func NewRepository(dbConn *sql.DB) *Repository {
	return &Repository{DB: dbConn}
}

// TryInsert 以「冲突即空操作」语义插入幂等记录以抢占处理权
//
// MySQL 直接插入并识别重复键，避免 clientFoundRows 将冲突的空更新也报告为 1 行。
// PostgreSQL 保留 ON CONFLICT，防止唯一键异常中止当前事务、无法反查。
func (r *Repository) TryInsert(ctx context.Context, row *SysBiz) (bool, error) {
	dialect := sqlmeta.Info(r.DB).Dialect
	q := bizInsert + bizTuple
	if dialect == enums.Postgres {
		q += " ON CONFLICT (biz_id,biz_sub_id) DO NOTHING"
	}
	n, err := sqlkit.Exec(ctx, r.DB, q, bizArgs(row)...)
	if err != nil {
		if dialect == enums.MySQL && db.IsDuplicateKey(err, dialect) {
			return false, nil
		}
		return false, errors.Wrap(err, "插入幂等记录失败")
	}
	return n == 1, nil
}

// FindByKey 按幂等键查询，记录不存在时返回 nil, nil
func (r *Repository) FindByKey(ctx context.Context, bizID, bizSubID string) (*SysBiz, error) {
	var row SysBiz
	err := sqlkit.One(ctx, r.DB, bizSelect+"AND biz_id=? AND biz_sub_id=? LIMIT 1", bizScan(&row), bizID, bizSubID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, errors.Wrap(err, "查询幂等记录失败")
	}
	// 未升级的 MySQL 表可能把大小写不同的键匹配到同一行，不能把它写回缓存。
	if row.BizID != bizID || row.BizSubID != bizSubID {
		return nil, errors.New("幂等键不完全匹配，请检查 t_sys_biz 的排序规则")
	}
	row.ResponseData, err = decodeDBSnapshot(row.ID, row.ResponseData)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// MarkCompleted 标记完成并缓存响应
func (r *Repository) MarkCompleted(ctx context.Context, id int64, responseData []byte) error {
	return r.markCompleted(ctx, id, nil, responseData)
}

func (r *Repository) markCompleted(ctx context.Context, id int64, key *Key, responseData []byte) error {
	stored, err := encodeDBSnapshot(id, responseData)
	if err != nil {
		return errors.Wrap(err, "编码幂等响应失败")
	}
	q := "UPDATE t_sys_biz SET status=?,response_data=?,update_time=? WHERE id=? AND status=? AND delete_time IS NULL"
	args := []any{StatusCompleted, stored, time.Now(), id, StatusProcessing}
	if key != nil {
		q += " AND biz_id=? AND biz_sub_id=?"
		args = append(args, key.BizID, key.BizSubID)
	}
	n, err := sqlkit.Exec(ctx, r.DB, q, args...)
	if err != nil {
		return errors.Wrap(err, "更新幂等记录状态失败")
	}
	if n == 0 {
		return errors.New("幂等记录状态更新未生效")
	}
	return nil
}

// DeleteStaleProcessing 批量删除超时仍处于 Processing 的幂等记录，返回实际删除条数
//
// 先查 ID 再按 ID 删除：DELETE ... LIMIT 是 MySQL 方言语法（PG 不支持），
// DELETE 同表子查询则相反（MySQL 拒绝、PG 允许），两步写法对两个方言都成立。
func (r *Repository) DeleteStaleProcessing(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, errors.New("清理批量大小必须大于 0")
	}
	ids, err := sqlkit.IDs(ctx, r.DB,
		"SELECT id FROM t_sys_biz WHERE status=? AND update_time<? ORDER BY update_time,id LIMIT ?",
		StatusProcessing, before, limit,
	)
	if err != nil {
		return 0, errors.Wrap(err, "查询超时幂等记录失败")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	// 再次核对状态和时间，避免删除扫描后才完成的请求。
	return sqlkit.Exec(ctx, r.DB,
		"DELETE FROM t_sys_biz WHERE status=? AND update_time<? AND id IN "+sqlkit.Placeholders(len(ids)),
		sqlkit.WithIDs([]any{StatusProcessing, before}, ids)...,
	)
}
