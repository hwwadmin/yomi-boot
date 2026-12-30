package idempotency

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/internal/sqlmeta"
)

func TestGuardSeparatesBusinessDatabases(t *testing.T) {
	a := newTestEnv(t)
	defer a.cleanup()
	db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_biz.sql"))
	defer done()
	b := NewGuard(NewRepository(db), a.guard.idGenerator, a.guard.redisService, a.guard.distLockFactory)
	key := testKey("shared")
	ctx := context.Background()
	legacy := "sysbiz:result:v2:" + key.BizID + ":" + key.BizSubID
	if err := a.client.Set(ctx, legacy, "\"legacy\"", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	first, err := Execute(a.guard, a.runner, ctx, key, func(context.Context) (string, error) { return "domainA", nil })
	if err != nil {
		t.Fatal(err)
	}
	if first != "domainA" {
		t.Fatalf("命中旧版本的无命名空间缓存: %q", first)
	}
	calls := 0
	fn := func(context.Context) (string, error) { calls++; return "domainB", nil }
	got, err := Execute(b, tx.NewLocalRunner(db), ctx, key, fn)
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := db.QueryRow("SELECT COUNT(*) FROM t_sys_biz WHERE delete_time IS NULL").Scan(&n); err != nil {
		t.Fatal(err)
	}
	t.Logf("B shared redis: returned=%q error=%v calls=%d B rows=%d", got, err, calls, n)
	if err := a.client.Del(ctx, b.resultRedisKey(key)).Err(); err != nil {
		t.Fatal(err)
	}
	after, err := Execute(b, tx.NewLocalRunner(db), ctx, key, fn)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("B after exact cache deletion: returned=%q calls=%d", after, calls)
	if got != "domainB" || after != got || calls != 1 || n != 1 || b.lockRedisKey(key) == a.guard.lockRedisKey(key) {
		t.Error("B replayed A without performing B")
	}
}

func TestCleanupRechecksProcessingStatus(t *testing.T) {
	db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_biz.sql"))
	defer done()
	ctx := context.Background()
	r := NewRepository(db)
	row := &SysBiz{ID: 1, BizID: "biz", BizSubID: "sub", OperationType: "op", Status: StatusProcessing, UpdateTime: time.Now().Add(-time.Hour)}
	ok, err := r.TryInsert(ctx, row)
	if err != nil || !ok {
		t.Fatal(err)
	}
	var called bool
	dbtest.BeforeSQL(db, func(ctx context.Context, q string) error {
		if !strings.HasPrefix(q, "DELETE ") {
			return nil
		}

		called = true
		if err := r.MarkCompleted(ctx, 1, []byte("42")); err != nil {
			t.Fatal(err)
		}

		return nil
	})
	n, err := r.DeleteStaleProcessing(ctx, time.Now().Add(-time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.FindByKey(ctx, "biz", "sub")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("completion committed before deletion=%v deleted=%d record=%v", called, n, got)
	if !called || got == nil || n != 0 || got.Status != StatusCompleted {
		t.Error("cleaner deleted a completed row")
	}
}

func TestGuardNamespace(t *testing.T) {
	db := func(kind enums.DbType, dsn string) *sql.DB {
		c, err := sqlmeta.New(kind, dsn, 0)
		if err != nil {
			t.Fatal(err)
		}
		pool := sql.OpenDB(c)
		t.Cleanup(func() { _ = pool.Close() })
		return pool
	}
	one := guardNamespace(db(enums.MySQL, "a:pw@tcp(localhost:3306)/one"), "")
	if one == "" || one != guardNamespace(db(enums.MySQL, "a:other@tcp(localhost:3306)/one"), "") || one == guardNamespace(db(enums.MySQL, "a:pw@tcp(localhost:3306)/two"), "") {
		t.Fatal("MySQL 命名空间应随数据库变化，密码轮换不应改变命名空间")
	}
	pg := func(schema string) string {
		return guardNamespace(db(enums.Postgres, "host=localhost user=app dbname=one search_path="+schema+" sslmode=disable"), "")
	}
	if pg("public") == "" || pg("public") == pg("archive") {
		t.Fatal("不同 PostgreSQL schema 未隔离")
	}
	if guardNamespace(nil, "orders") == guardNamespace(nil, "stock") || guardNamespace(nil, "") != "" {
		t.Fatal("自定义命名空间或无数据源时的降级策略异常")
	}
}
