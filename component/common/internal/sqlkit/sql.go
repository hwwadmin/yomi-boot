// Package sqlkit runs the framework's parameterized SQL on the bound transaction.
package sqlkit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/internal/sqlmeta"
)

// Bind 仅用于框架内固定 SQL 模板，模板里的问号全部为参数占位符。
func Bind(pool *sql.DB, q string) string {
	if sqlmeta.Info(pool).Dialect != enums.Postgres {
		return q
	}
	var b strings.Builder
	i := 1
	for {
		pos := strings.IndexByte(q, '?')
		if pos < 0 {
			b.WriteString(q)
			return b.String()
		}
		b.WriteString(q[:pos])
		b.WriteByte('$')
		b.WriteString(strconv.Itoa(i))
		i++
		q = q[pos+1:]
	}
}

func Placeholders(n int) string { return "(" + strings.TrimSuffix(strings.Repeat("?,", n), ",") + ")" }

func WithIDs(args []any, ids []int64) []any {
	for _, id := range ids {
		args = append(args, id)
	}
	return args
}

func trace(ctx context.Context, pool *sql.DB, start time.Time, q string, n int64, err error) {
	elapsed := time.Since(start)
	threshold := sqlmeta.Info(pool).Slow
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logger.Error(ctx, "SQL 执行失败", "sql", q, "rows", n, "elapsed_ms", elapsed.Milliseconds(), "error_type", fmt.Sprintf("%T", err))
		}
	} else if threshold > 0 && elapsed > threshold {
		logger.Warn(ctx, "慢 SQL", "sql", q, "rows", n, "elapsed_ms", elapsed.Milliseconds(), "threshold_ms", threshold.Milliseconds())
	}
}

func Exec(ctx context.Context, pool *sql.DB, q string, args ...any) (n int64, err error) {
	start := time.Now()
	q = Bind(pool, q)
	result, err := tx.Exec(ctx, pool).ExecContext(ctx, q, args...)
	if err == nil {
		n, err = result.RowsAffected()
	}
	trace(ctx, pool, start, q, n, err)
	return n, err
}

func One(ctx context.Context, pool *sql.DB, q string, dest []any, args ...any) error {
	start := time.Now()
	q = Bind(pool, q)
	err := tx.Exec(ctx, pool).QueryRowContext(ctx, q, args...).Scan(dest...)
	var n int64
	if err == nil {
		n = 1
	}
	trace(ctx, pool, start, q, n, err)
	return err
}

func Many[T any](ctx context.Context, pool *sql.DB, q string, dest func(*T) []any, args ...any) (out []T, err error) {
	start := time.Now()
	q = Bind(pool, q)
	defer func() { trace(ctx, pool, start, q, int64(len(out)), err) }()
	rows, err := tx.Exec(ctx, pool).QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row T
		if err := rows.Scan(dest(&row)...); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func IDs(ctx context.Context, pool *sql.DB, q string, args ...any) ([]int64, error) {
	return Many(ctx, pool, q, func(x *int64) []any { return []any{x} }, args...)
}

// Insert 兼容数据库分配的自增主键。框架正常写入使用已生成的 ID。
func Insert(ctx context.Context, pool *sql.DB, id *int64, q string, args ...any) (int64, error) {
	if *id != 0 || sqlmeta.Info(pool).Dialect != enums.MySQL {
		return Exec(ctx, pool, q, args...)
	}
	start := time.Now()
	result, err := tx.Exec(ctx, pool).ExecContext(ctx, q, args...)
	var n int64
	if err == nil {
		n, err = result.RowsAffected()
	}
	if err == nil && n == 1 {
		*id, err = result.LastInsertId()
	}
	trace(ctx, pool, start, q, n, err)
	return n, err
}
