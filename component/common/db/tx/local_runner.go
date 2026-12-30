// 本地事务执行器
//
// @author zwei

package tx

import (
	"context"
	"database/sql"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

// DefaultAutonomousTimeout 是自治事务未指定超时（timeout <= 0）时使用的默认超时
const DefaultAutonomousTimeout = 3 * time.Second

// LocalRunner 表示绑定单一 SQL 数据源的本地事务执行器，实现 Runner 与 Executor
type LocalRunner struct {
	root *sql.DB
}

var _ Executor = (*LocalRunner)(nil)

// NewLocalRunner 创建本地事务执行器；root 必须是数据源根句柄
func NewLocalRunner(root *sql.DB) *LocalRunner {
	if root == nil {
		panic("tx: NewLocalRunner root 不能为 nil")
	}
	return &LocalRunner{root: root}
}

// UsesRoot 判断仓储能否通过同一个根句柄获取本地事务。不同连接池不共享上下文键。
func (r *LocalRunner) UsesRoot(root *sql.DB) bool {
	return r != nil && root != nil && r.root == root
}

// Run 在本地事务中执行回调，回调返回 error 时自动回滚，否则自动提交。
// ctx 已在同一数据源的事务中时为嵌套调用：复用该事务，不再新开连接，提交或回滚由最外层决定。
func (r *LocalRunner) Run(ctx context.Context, fn func(ctx context.Context) error) error {
	if fn == nil {
		return nil
	}

	if _, ok := FromContext(ctx, r.root); ok {
		return fn(ctx)
	}

	return r.run(ctx, fn)
}

func (r *LocalRunner) run(ctx context.Context, fn func(context.Context) error) error {
	if r.root == nil {
		return errors.New("LocalRunner 未绑定连接池")
	}
	active, err := r.root.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = active.Rollback() }()
	if err := fn(WithContext(ctx, r.root, active)); err != nil {
		return err
	}
	return active.Commit()
}

// InTx 报告 ctx 是否已绑定本数据源的事务（嵌套复用形态，提交点归最外层所有）
func (r *LocalRunner) InTx(ctx context.Context) bool {
	_, ok := FromContext(ctx, r.root)
	return ok
}

// RunAutonomous 在独立连接上执行自治事务：回调返回 error 时回滚，否则提交。
// 与 ctx 中已有的事务互不影响：外层回滚不会撤销这里的写入，这里的失败也不会回滚外层。
// 回调 ctx 不随调用方取消（保留 ctx 值），超时由 timeout 控制，timeout <= 0 时取默认值。
// 每次调用额外占用一条连接，须为 max_open_conns 预留余量；回调内不得使用外层事务对象。
func (r *LocalRunner) RunAutonomous(ctx context.Context, timeout time.Duration, fn func(ctx context.Context) error) error {
	if fn == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = DefaultAutonomousTimeout
	}

	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	return r.run(actx, fn)
}
