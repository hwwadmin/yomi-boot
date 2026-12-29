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
