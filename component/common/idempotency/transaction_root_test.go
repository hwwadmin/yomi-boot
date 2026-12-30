package idempotency

import (
	"context"
	"errors"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
)

// 只暴露 Runner 契约，验证自定义执行器同样不能绕过事务绑定检查。
type wrappedRunner struct{ tx.Runner }

func TestGuardRejectsNestedBeforeCache(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	ctx := context.Background()
	key := testKey("savepoint-root")
	calls := 0
	fn := func(context.Context) (string, error) { calls++; return "created", nil }
	check := func() {
		t.Helper()
		err := env.runner.Run(ctx, func(outer context.Context) error {
			_, err := Execute(env.guard, env.runner, outer, key, fn)
			return err
		})
		if !errors.Is(err, ErrNestedTx) {
			t.Fatalf("外层事务内不得提前回放: %v", err)
		}
	}
	check()
	cached, err := env.client.Exists(ctx, env.guard.resultRedisKey(key)).Result()
	if err != nil || cached != 0 || calls != 0 {
		t.Fatalf("回滚后缓存=%d 调用=%d err=%v", cached, calls, err)
	}
	if got, err := Execute(env.guard, env.runner, ctx, key, fn); err != nil || got != "created" || calls != 1 {
		t.Fatalf("正常重试: %q calls=%d err=%v", got, calls, err)
	}
	check() // 已缓存的结果也不能掩盖错误的事务接线。
}

func TestGuardRejectsMismatchedRootBeforeClaimOrReplay(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	ctx := context.Background()
	wrong := tx.NewLocalRunner(dbtest.OtherPool(t))
	key := testKey("wrong-root")
	calls := 0
	fn := func(context.Context) (string, error) {
		calls++
		return "created", nil
	}
	for _, runner := range []tx.Runner{wrong, wrappedRunner{wrong}} {
		err := runner.Run(ctx, func(outer context.Context) error {
			_, err := ExecuteInTx(env.guard, runner, outer, key, fn)
			return err
		})
		if !errors.Is(err, ErrTransactionMismatch) {
			t.Fatalf("嵌套事务未拒绝错配根句柄: %v", err)
		}
		if _, err := Execute(env.guard, runner, ctx, key, fn); !errors.Is(err, ErrTransactionMismatch) {
			t.Fatalf("最外层未拒绝错配根句柄: %v", err)
		}
	}
	row, err := env.guard.repo.FindByKey(ctx, key.BizID, key.BizSubID)
	if err != nil || row != nil || calls != 0 {
		t.Fatalf("拒绝前发生写入: row=%+v calls=%d err=%v", row, calls, err)
	}
	if _, err := Execute(env.guard, env.runner, ctx, key, fn); err != nil || calls != 1 {
		t.Fatalf("正确接线应可重试: calls=%d err=%v", calls, err)
	}
	if _, err := Execute(env.guard, wrong, ctx, key, fn); !errors.Is(err, ErrTransactionMismatch) {
		t.Fatalf("缓存回放前应拒绝错配根句柄: %v", err)
	}
}

func TestGuardRejectsOuterSessionOnSamePool(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	ctx := context.Background()
	key := testKey("session-rollback")
	session := env.db
	if _, err := env.db.Exec("CREATE TABLE test_orders (id BIGINT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	calls := 0
	order := func(c context.Context) (string, error) {
		calls++
		_, err := tx.Exec(c, session).ExecContext(c, "INSERT INTO test_orders VALUES (1)")
		return "placed", err
	}
	rollback := errors.New("outer rollback")
	err := tx.NewLocalRunner(session).Run(ctx, func(outer context.Context) error {
		if _, err := Execute(env.guard, env.runner, outer, key, order); !errors.Is(err, ErrNestedTx) {
			t.Errorf("未识别同一连接池上的外层事务: %v", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var n int64
	if err := env.db.QueryRow("SELECT COUNT(*) FROM test_orders WHERE 1=1").Scan(&n); err != nil || n != 0 || calls != 0 {
		t.Fatalf("订单写入不应开始: rows=%d calls=%d err=%v", n, calls, err)
	}
	if row, err := env.guard.repo.FindByKey(ctx, key.BizID, key.BizSubID); err != nil || row != nil {
		t.Fatalf("残留幂等记录: %+v %v", row, err)
	}
	if count, err := env.client.Exists(ctx, env.guard.resultRedisKey(key)).Result(); err != nil || count != 0 {
		t.Fatalf("残留成功缓存: %d %v", count, err)
	}
	// 即使后续有了有效缓存，也要在回放之前拒绝相同的错误接线。
	if _, err := Execute(env.guard, env.runner, ctx, key, func(context.Context) (string, error) { return "ok", nil }); err != nil {
		t.Fatal(err)
	}
	err = tx.NewLocalRunner(session).Run(ctx, func(outer context.Context) error {
		_, err := Execute(env.guard, env.runner, outer, key, order)
		return err
	})
	if !errors.Is(err, ErrNestedTx) {
		t.Fatalf("不能通过缓存绕过事务检查: %v", err)
	}
}
