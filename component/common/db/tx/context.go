package tx

import (
	"context"
	"database/sql"
	"errors"
)

// DBTX 是连接池和事务共有的 SQL 执行能力。
type DBTX interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type ctxKey struct{ root *sql.DB }

type bindingKey struct{}

func HasBinding(ctx context.Context) bool { return ctx != nil && ctx.Value(bindingKey{}) != nil }

func HasPoolBinding(ctx context.Context, root *sql.DB) bool {
	return ctx != nil && root != nil && ctx.Value(ctxKey{root}) != nil
}

// WithContext 供外部事务执行器绑定自己在 root 上开启的事务。事务的提交权仍归调用方。
func WithContext(ctx context.Context, root *sql.DB, active *sql.Tx) context.Context {
	ctx = context.WithValue(ctx, bindingKey{}, true)
	return context.WithValue(ctx, ctxKey{root}, active)
}

func FromContext(ctx context.Context, root *sql.DB) (*sql.Tx, bool) {
	if ctx == nil || root == nil {
		return nil, false
	}
	t, ok := ctx.Value(ctxKey{root}).(*sql.Tx)
	return t, ok && t != nil
}

var ErrTransactionRequired = errors.New("tx: 需要当前根句柄绑定的真实事务")

func Require(ctx context.Context, root *sql.DB) (*sql.Tx, error) {
	t, ok := FromContext(ctx, root)
	if !ok {
		return nil, ErrTransactionRequired
	}
	return t, nil
}

func Exec(ctx context.Context, root *sql.DB) DBTX {
	if t, ok := FromContext(ctx, root); ok {
		return t
	}
	return root
}
