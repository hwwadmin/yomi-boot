package idempotency

import (
	"context"
	"errors"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"gorm.io/gorm"
)

// 只暴露 Runner 契约，验证自定义执行器同样不能绕过事务绑定检查。
type wrappedRunner struct{ tx.Runner }

func TestGuardRejectsSavepointBeforeCache(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	ctx := context.Background()
	key := testKey("savepoint-root")
	calls := 0
	fn := func(context.Context) (string, error) { calls++; return "created", nil }
	check := func() {
		t.Helper()
		err := env.db.Transaction(func(outer *gorm.DB) error {
			g := NewGuard(NewRepository(outer), env.guard.idGenerator, env.guard.redisService, env.guard.distLockFactory)
			_, err := Execute(g, tx.NewLocalRunner(outer), ctx, key, fn)
			return err
		})
		if !errors.Is(err, ErrTransactionMismatch) {
			t.Fatalf("使用事务对象充当根句柄应被拒绝: %v", err)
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
	wrong := tx.NewLocalRunner(env.db.Session(&gorm.Session{}))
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
	session := env.db.Session(&gorm.Session{})
	if err := env.db.Exec("CREATE TABLE test_orders (id BIGINT PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	calls := 0
	order := func(c context.Context) (string, error) {
		calls++
		return "placed", tx.Exec(c, session).Exec("INSERT INTO test_orders VALUES (1)").Error
	}
	rollback := errors.New("outer rollback")
	err := tx.NewLocalRunner(session).Run(ctx, func(outer context.Context) error {
		if _, err := Execute(env.guard, env.runner, outer, key, order); !errors.Is(err, ErrTransactionMismatch) {
			t.Errorf("未识别派生句柄上的外层事务: %v", err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var n int64
	if err := env.db.Table("test_orders").Count(&n).Error; err != nil || n != 0 || calls != 0 {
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
	if !errors.Is(err, ErrTransactionMismatch) {
		t.Fatalf("不能通过缓存绕过事务检查: %v", err)
	}
}
