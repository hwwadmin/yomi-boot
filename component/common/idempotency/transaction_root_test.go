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
