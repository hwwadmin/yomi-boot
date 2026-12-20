package idempotency

import (
	"context"
	"testing"
)

func TestExecuteCaseSensitiveKeys(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	if err := env.client.Set(context.Background(), "sysbiz:result:ordera:sub", `"old-result"`, 0).Err(); err != nil {
		t.Fatal(err)
	}
	calls := 0
	for _, s := range []string{"OrderA", "ordera", "OrderA", "ordera"} {
		k := Key{BizID: s, BizSubID: "sub", OperationType: "test"}
		v, err := Execute(env.guard, env.runner, context.Background(), k, func(context.Context) (string, error) {
			calls++
			return "result-" + s, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("key=%s returned=%s business calls=%d", s, v, calls)
		if v != "result-"+s {
			t.Error("unexpected result for distinct ID")
		}
	}
	if calls != 2 {
		t.Fatalf("两组不同键应各执行一次，实际 %d", calls)
	}
}

func TestLegacyCollationCannotReplayWrongResult(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	if err := env.db.Exec("ALTER TABLE t_sys_biz CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci").Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := Key{BizID: "OrderA", BizSubID: "sub", OperationType: "test"}
	if _, err := Execute(env.guard, env.runner, ctx, key, func(context.Context) (string, error) { return "first", nil }); err != nil {
		t.Fatal(err)
	}
	key.BizID = "ordera"
	v, err := Execute(env.guard, env.runner, ctx, key, func(context.Context) (string, error) { t.Fatal("旧表应先完成迁移"); return "", nil })
	if err == nil || v != "" {
		t.Fatalf("旧库不应返回其他键的结果，v=%q err=%v", v, err)
	}
}
