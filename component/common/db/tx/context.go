// 事务上下文传递
//
// @author zwei

package tx

import (
	"context"

	"gorm.io/gorm"
)

// ctxKey 以数据源根句柄为键，隔离不同数据源的事务上下文
type ctxKey struct {
	root *gorm.DB
}

type bindingKey struct{}

// WithContext 将数据源 root 的事务实例 gtx 写入上下文
func WithContext(ctx context.Context, root, gtx *gorm.DB) context.Context {
	// 保留各数据源独立的查找键，同时让要求原子写入的调用者区分裸上下文与错配的事务。
	ctx = context.WithValue(ctx, bindingKey{}, true)
	return context.WithValue(ctx, ctxKey{root: root}, gtx)
}

// HasBinding 报告上下文是否有任意数据源的事务绑定。具体事务仍须通过 FromContext 获取。
func HasBinding(ctx context.Context) bool {
	return ctx.Value(bindingKey{}) != nil
}

// IsTransaction 检查 GORM 连接是否已在事务内。此时再次调用 Transaction 可能仅创建保存点。
func IsTransaction(db *gorm.DB) bool {
	if db == nil || db.Statement == nil {
		return false
	}
	committer, ok := db.Statement.ConnPool.(gorm.TxCommitter)
	return ok && committer != nil
}

// FromContext 读取数据源 root 当前的事务实例
func FromContext(ctx context.Context, root *gorm.DB) (*gorm.DB, bool) {
	gtx, ok := ctx.Value(ctxKey{root: root}).(*gorm.DB)
	return gtx, ok
}

// Exec 返回数据源 root 当前可用的 GORM 实例：事务内返回事务实例，否则返回根句柄；
// 两种情况都应用调用方 ctx，使超时、取消与 ctx 值生效
func Exec(ctx context.Context, root *gorm.DB) *gorm.DB {
	if gtx, ok := FromContext(ctx, root); ok {
		return gtx.WithContext(ctx)
	}
	return root.WithContext(ctx)
}
