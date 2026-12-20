package repo_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestOutboxClaimOwnership(t *testing.T) {
	db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../../sql/mysql/t_sys_event.sql"))
	defer done()
	ctx := context.Background()
	r := repo.NewOutboxRepo(db)
	if err := r.Insert(ctx, &model.SysEventOutbox{ID: 1, ServiceName: "s", EventID: "abc", Topic: "op", Status: model.OutboxStatusPending}); err != nil {
		t.Fatal(err)
	}
	a, err := r.FetchPending(ctx, "s", 1)
	if err != nil || len(a) != 1 {
		t.Fatal(a, err)
	}
	b, err := r.FetchPending(ctx, "s", 1)
	if err != nil || len(b) != 1 {
		t.Fatal(b, err)
	}
	idsA, first, err := r.MarkFetchedBatch(ctx, []int64{a[0].ID}, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	idsB, _, err := r.MarkFetchedBatch(ctx, []int64{b[0].ID}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("first claim=%v, second claim=%v", idsA, idsB)
	if len(idsA) != 1 || first == "" || len(idsB) != 0 {
		t.Error("already claimed row incorrectly returned a second time")
	}
	if err := r.Insert(ctx, &model.SysEventOutbox{ID: 2, ServiceName: "s", EventID: "def", Topic: "op", Status: model.OutboxStatusPending}); err != nil {
		t.Fatal(err)
	}
	partial, other, err := r.MarkFetchedBatch(ctx, []int64{1, 2}, time.Now())
	if err != nil || len(partial) != 1 || partial[0] != 2 || other == first || other == "" {
		t.Fatalf("部分认领只能返回本轮抢到的行，ids=%v err=%v", partial, err)
	}
	n, err := r.ResetFetchedTimeout(ctx, "s", time.Now().Add(-30*time.Second), 1)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	idsC, current, err := r.MarkFetchedBatch(ctx, []int64{1}, time.Now())
	if err != nil || len(idsC) != 1 || current == first || current == "" {
		t.Fatal(idsC, err)
	}
	if err := r.RestorePendingBatch(ctx, idsA, first); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.MarkSentSuccess(ctx, idsA[0], time.Now(), first); err != nil || ok {
		t.Fatalf("旧批次不能回写成功: %v, %v", ok, err)
	}
	oldFailed, err := r.MarkSentFail(ctx, a[0].ID, first)
	if err != nil {
		t.Fatal(err)
	}
	newSuccess, err := r.MarkSentSuccess(ctx, idsC[0], time.Now(), current)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := r.FindByIDs(ctx, idsC)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after re-claim: stale failure accepted=%v, current success accepted=%v, final status=%s", oldFailed, newSuccess, rows[0].Status)
	if oldFailed || !newSuccess || rows[0].Status != model.OutboxStatusSentSuccess {
		t.Error("previous sender overrode active sender")
	}
}

// 先提交发送成功，再让等待行锁的回收器继续更新。
func TestPostgresResetRechecksStatus(t *testing.T) {
	port, name, done := dbtest.PostgresStartInfo(t)
	defer done()
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", dbtest.Host, port, dbtest.PostgresUser, dbtest.PostgresPassword, name)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	schema, err := os.ReadFile("../../../../sql/pgsql/t_sys_event.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	old := time.Now().Add(-time.Hour)
	r := repo.NewOutboxRepo(db)
	if err = r.Insert(ctx, &model.SysEventOutbox{ID: 1, ServiceName: "s", EventID: "abc", Topic: "op", Status: model.OutboxStatusFetched, FetchTime: &old, FetchToken: "first"}); err != nil {
		t.Fatal(err)
	}
	writer := db.WithContext(ctx).Begin()
	defer writer.Rollback()
	var pid int
	if err = writer.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
		t.Fatal(err)
	}
	ok, err := repo.NewOutboxRepo(writer).MarkSentSuccess(ctx, 1, time.Now(), "first")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	type outcome struct {
		n   int64
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		n, err := r.ResetFetchedTimeout(ctx, "s", time.Now().Add(-time.Minute), 1)
		ch <- outcome{n, err}
	}()
	for {
		var blocked bool
		err = pool.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(time.Millisecond * 10)
	}
	if err = writer.Commit().Error; err != nil {
		t.Fatal(err)
	}
	result := <-ch
	if result.err != nil {
		t.Fatal(result.err)
	}
	rows, err := r.FindByIDs(ctx, []int64{1})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("success committed, timeout reset count=%d, final status=%s, sent_time set=%v", result.n, rows[0].Status, rows[0].SentTime != nil)
	if rows[0].Status != model.OutboxStatusSentSuccess || result.n != 0 {
		t.Error("timeout overwrote committed success")
	}
}
