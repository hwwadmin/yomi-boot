package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

type conflictingID int64

func (id conflictingID) NextID() (int64, error) { return int64(id), nil }

func TestGuardClientFoundRowsDoesNotClaimDuplicate(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	cfg := env.db.Dialector.(*mysql.Dialector).DSNConfig.Clone()
	cfg.ClientFoundRows = true
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	ctx := context.Background()
	repo := NewRepository(db)
	row := SysBiz{ID: 993, BizID: "prior", BizSubID: "sub", OperationType: "op", Status: StatusProcessing}
	if claimed, err := repo.TryInsert(ctx, &row); err != nil || !claimed {
		t.Fatalf("首次插入失败: claimed=%t err=%v", claimed, err)
	}
	dup := row
	dup.ID++
	if claimed, err := repo.TryInsert(ctx, &dup); err != nil || claimed {
		t.Fatalf("相同业务键不应再次抢占: claimed=%t err=%v", claimed, err)
	}
	g := NewGuard(repo, conflictingID(row.ID), env.guard.redisService, env.guard.distLockFactory)
	key := testKey("other")
	calls := 0
	_, err = Execute(g, tx.NewLocalRunner(db), ctx, key, func(context.Context) (string, error) {
		calls++
		return "other-result", nil
	})
	if !errors.Is(err, ErrDuplicateWithoutRecord) || calls != 0 {
		t.Errorf("主键冲突不应执行业务: calls=%d err=%v", calls, err)
	}
	if err := repo.markCompleted(ctx, row.ID, &key, []byte("1")); err == nil {
		t.Error("不得完成其他业务键的记录")
	}
	prior, err := repo.FindByKey(ctx, row.BizID, row.BizSubID)
	if err != nil || prior == nil || prior.Status != StatusProcessing || len(prior.ResponseData) != 0 {
		t.Fatalf("旧行被改写: row=%+v err=%v", prior, err)
	}
	if n, err := env.client.Exists(ctx, g.resultRedisKey(key)).Result(); err != nil || n != 0 {
		t.Fatalf("冲突后不应写成功缓存: count=%d err=%v", n, err)
	}
}

func TestGuardReplayPreservesLargeNumbers(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	ctx := context.Background()
	key := testKey("integer")
	const id int64 = 1891234567890123456
	calls := 0
	fn := func(context.Context) (map[string]any, error) {
		calls++
		return map[string]any{"id": id}, nil
	}
	for _, phase := range []string{"first", "cache", "db"} {
		if phase == "db" {
			if n, err := env.client.Del(ctx, env.guard.resultRedisKey(key)).Result(); err != nil || n != 1 {
				t.Fatalf("清除缓存失败: n=%d err=%v", n, err)
			}
		}
		got, err := Execute(env.guard, env.runner, ctx, key, fn)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(got)
		if err != nil || string(raw) != `{"id":1891234567890123456}` || calls != 1 {
			t.Fatalf("%s: payload=%s calls=%d err=%v", phase, raw, calls, err)
		}
	}
	if n, err := unmarshalResult[int64]([]byte("1891234567890123456\n")); err != nil || n != id {
		t.Fatalf("int64 字段解码失败: n=%d err=%v", n, err)
	}
	if _, err := unmarshalResult[any]([]byte("1 2")); err == nil {
		t.Fatal("不应接受带尾随内容的快照")
	}
}
