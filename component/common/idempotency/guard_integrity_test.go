package idempotency

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
)

type conflictingID int64

func (id conflictingID) NextID() (int64, error) { return int64(id), nil }

func TestGuardClientFoundRowsDoesNotClaimDuplicate(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	port, name, done := dbtest.StartInfo(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_biz.sql"))
	defer done()
	db, err := sql.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?parseTime=true&clientFoundRows=true", dbtest.User, dbtest.Password, dbtest.Host, port, name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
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

func TestGuardExactNumberReplayAfterCacheEviction(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	ctx := context.Background()
	key := testKey("decimal")
	rk := env.guard.resultRedisKey(key)
	calls := 0
	const want = `[123456789012345678.99,12345678901234567890123456789,1.2300e-35]`
	fn := func(context.Context) ([]json.Number, error) {
		calls++
		return []json.Number{"123456789012345678.99", "12345678901234567890123456789", "1.2300e-35"}, nil
	}
	for _, phase := range []string{"first", "cache", "database", "refilled"} {
		if phase == "database" {
			if n, err := env.client.Del(ctx, rk).Result(); err != nil || n != 1 {
				t.Fatalf("清除缓存失败: %d %v", n, err)
			}
		}
		got, err := Execute(env.guard, env.runner, ctx, key, fn)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(got)
		if err != nil || string(raw) != want || calls != 1 {
			t.Fatalf("%s: got=%s calls=%d err=%v", phase, raw, calls, err)
		}
		if cache, err := env.client.Get(ctx, rk).Result(); err != nil || cache != want {
			t.Fatalf("%s: cache=%s err=%v", phase, cache, err)
		}
	}
}

func TestDBSnapshotLegacyAndReservedKey(t *testing.T) {
	for _, input := range []string{"", `{"order":42}`, `{"__yomi_snapshot_v1:7":"42"}`, `123456789012345678.99`} {
		encoded, err := encodeDBSnapshot(7, []byte(input))
		if err != nil {
			t.Fatal(err)
		}
		if input == `{"order":42}` && string(encoded) != input {
			t.Fatal("普通快照应沿用旧格式")
		}
		decoded, err := decodeDBSnapshot(7, encoded)
		if err != nil || string(decoded) != input {
			t.Fatalf("快照往返失败: %q -> %q -> %q err=%v", input, encoded, decoded, err)
		}
	}
	const legacy = `{"amount":123.45}`
	if got, err := decodeDBSnapshot(7, []byte(legacy)); err != nil || string(got) != legacy {
		t.Fatalf("历史快照无法回放: %q %v", got, err)
	}
	if _, err := decodeDBSnapshot(7, []byte(`{"__yomi_snapshot_v1:7":"{"}`)); err == nil {
		t.Fatal("损坏的快照封装不能当成业务结果")
	}
}

func TestGuardRepairsCorruptCacheOnlyFromCompletedRecord(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	ctx := context.Background()
	calls := 0
	fn := func(context.Context) (string, error) { calls++; return "done", nil }
	key := testKey("broken-cache")
	if _, err := Execute(env.guard, env.runner, ctx, key, fn); err != nil {
		t.Fatal(err)
	}
	corrupt := func(key Key) {
		t.Helper()
		if err := env.client.Set(ctx, env.guard.resultRedisKey(key), "{", 0).Err(); err != nil {
			t.Fatal(err)
		}
	}
	corrupt(key)
	if got, err := Execute(env.guard, env.runner, ctx, key, fn); err != nil || got != "done" || calls != 1 {
		t.Fatalf("回源失败: got=%q calls=%d err=%v", got, calls, err)
	}
	if cache, err := env.client.Get(ctx, env.guard.resultRedisKey(key)).Result(); err != nil || cache != `"done"` {
		t.Fatalf("缓存没有修复: %q %v", cache, err)
	}
	missing := testKey("broken-no-db")
	corrupt(missing)
	if _, err := Execute(env.guard, env.runner, ctx, missing, fn); err == nil || calls != 1 {
		t.Fatalf("没有可信记录时不应执行业务: calls=%d err=%v", calls, err)
	}
}
