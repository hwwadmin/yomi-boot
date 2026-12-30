// t_sys_biz 仓储冲突语义与超时清理的集成测试
//
// @author zwei

package idempotency

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
)

// TestRepository_TryInsert 抢占成功与唯一键冲突的判定
func TestRepository_TryInsert(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	repo := NewRepository(env.db)
	ctx := context.Background()

	newRow := func(id int64, bizID, bizSubID string) *SysBiz {
		return &SysBiz{
			ID:    id,
			BizID: bizID, BizSubID: bizSubID,
			OperationType: "TEST_OP", Status: StatusProcessing,
		}
	}

	claimed, err := repo.TryInsert(ctx, newRow(1, "b1", "s1"))
	if err != nil || !claimed {
		t.Fatalf("首插应抢占成功, claimed=%v, err=%v", claimed, err)
	}

	claimed, err = repo.TryInsert(ctx, newRow(2, "b1", "s1"))
	if err != nil || claimed {
		t.Fatalf("同键应判定冲突且不报错, claimed=%v, err=%v", claimed, err)
	}

	claimed, err = repo.TryInsert(ctx, newRow(3, "b1", "s2"))
	if err != nil || !claimed {
		t.Fatalf("不同子键应抢占成功, claimed=%v, err=%v", claimed, err)
	}
}

// TestRepository_TryInsert_TxAliveAfterConflict 冲突后事务仍可用——PG 语句级中止修复的核心契约
func TestRepository_TryInsert_TxAliveAfterConflict(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	repo := NewRepository(env.db)
	runner := tx.NewLocalRunner(env.db)

	err := runner.Run(context.Background(), func(txCtx context.Context) error {
		claimed, err := repo.TryInsert(txCtx, &SysBiz{
			ID:    10,
			BizID: "b2", BizSubID: "s2", OperationType: "TEST_OP", Status: StatusProcessing,
		})
		if err != nil || !claimed {
			t.Errorf("事务内首插应抢占成功, claimed=%v, err=%v", claimed, err)
			return nil
		}
		claimed, err = repo.TryInsert(txCtx, &SysBiz{
			ID:    11,
			BizID: "b2", BizSubID: "s2", OperationType: "TEST_OP", Status: StatusProcessing,
		})
		if err != nil || claimed {
			t.Errorf("事务内同键应判定冲突且不报错, claimed=%v, err=%v", claimed, err)
			return nil
		}
		// 冲突后同事务的兜底查询必须可用，否则 PG 下回放会拿到 transaction aborted
		found, err := repo.FindByKey(txCtx, "b2", "s2")
		if err != nil || found == nil || found.ID != 10 {
			t.Errorf("冲突后同事务查询应可用, found=%v, err=%v", found, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("事务执行失败: %v", err)
	}
}

// TestRepository_DeleteStaleProcessing 只清理过期 Processing 记录，limit 生效
func TestRepository_DeleteStaleProcessing(t *testing.T) {
	env := newTestEnv(t)
	defer env.cleanup()
	repo := NewRepository(env.db)
	ctx := context.Background()

	seed := func(id int64, bizID string) {
		t.Helper()
		claimed, err := repo.TryInsert(ctx, &SysBiz{
			ID:    id,
			BizID: bizID, BizSubID: "s", OperationType: "TEST_OP", Status: StatusProcessing,
		})
		if err != nil || !claimed {
			t.Fatalf("造数失败 id=%d, claimed=%v, err=%v", id, claimed, err)
		}
	}
	seed(100, "stale-1")
	seed(101, "stale-2")
	seed(102, "fresh")

	// 回拨过期记录的 update_time
	backdate := func(ids []int64) {
		t.Helper()
		if _, err := env.db.Exec("UPDATE t_sys_biz SET update_time=? WHERE id IN (?,?)", time.Now().Add(-2*time.Hour), ids[0], ids[1]); err != nil {
			t.Fatalf("回拨 update_time 失败: %v", err)
		}
	}
	backdate([]int64{100, 101})

	count, err := repo.DeleteStaleProcessing(ctx, time.Now().Add(-time.Hour), 100)
	if err != nil || count != 2 {
		t.Fatalf("应清理 2 条过期记录, count=%d, err=%v", count, err)
	}
	var remaining int64
	if err := env.db.QueryRow("SELECT COUNT(*) FROM t_sys_biz WHERE delete_time IS NULL").Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("未过期记录应保留, remaining=%d", remaining)
	}

	seed(103, "stale-3")
	seed(104, "stale-4")
	backdate([]int64{103, 104})
	count, err = repo.DeleteStaleProcessing(ctx, time.Now().Add(-time.Hour), 1)
	if err != nil || count != 1 {
		t.Fatalf("limit=1 应只清理 1 条, count=%d, err=%v", count, err)
	}
}

// 在真实 PostgreSQL 事务中验证重复插入不会使后续反查失效。
func TestTryInsertPostgres(t *testing.T) {
	port, name, done := dbtest.PostgresStartInfo(t)
	defer done()
	pool, err := sql.Open("pgx", fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", dbtest.Host, port, dbtest.PostgresUser, dbtest.PostgresPassword, name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pool.Close() }()
	ddl, err := os.ReadFile("../../../sql/pgsql/t_sys_biz.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(string(ddl)); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(pool)
	err = tx.NewLocalRunner(pool).Run(t.Context(), func(ctx context.Context) error {
		for i := 1; i <= 2; i++ {
			ok, err := repo.TryInsert(ctx, &SysBiz{ID: int64(i), BizID: "b", BizSubID: "s", OperationType: "op", Status: StatusProcessing})
			if err != nil || ok != (i == 1) {
				return fmt.Errorf("insert %d: %v %v", i, ok, err)
			}
		}
		if err := repo.MarkCompleted(ctx, 1, []byte("42")); err != nil {
			return err
		}
		row, err := repo.FindByKey(ctx, "b", "s")
		if err != nil || row == nil || row.ID != 1 || string(row.ResponseData) != "42" {
			return fmt.Errorf("replay: %+v %v", row, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
