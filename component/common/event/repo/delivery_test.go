package repo_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
)

func TestPostgresPublishConflictTargetsOnlyBusinessKey(t *testing.T) {
	conn := newPostgresEventDB(t)
	r := repo.NewOutboxRepo(conn)
	ctx := context.Background()
	insert := func(ctx context.Context, id int64, event string) (bool, error) {
		return r.InsertForPublish(ctx, &model.SysEventOutbox{
			ID: id, ServiceName: "s", EventID: event, Topic: "orders", Status: model.OutboxStatusPending,
		}, enums.Postgres)
	}
	if dup, err := insert(ctx, 1, "a"); err != nil || dup {
		t.Fatalf("首次写入: duplicate=%v err=%v", dup, err)
	}
	if dup, err := insert(ctx, 1, "b"); err == nil || dup {
		t.Fatalf("主键冲突: duplicate=%v err=%v", dup, err)
	}
	err := tx.NewLocalRunner(conn).Run(ctx, func(c context.Context) error {
		if dup, err := insert(c, 2, "a"); err != nil || !dup {
			return fmt.Errorf("业务键冲突: duplicate=%v err=%v", dup, err)
		}
		_, err := insert(c, 3, "b")
		return err
	})
	if err != nil {
		t.Fatalf("业务键重复后事务应能继续: %v", err)
	}
}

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

func newPostgresEventDB(t *testing.T) *sql.DB {
	t.Helper()
	port, name, done := dbtest.PostgresStartInfo(t)
	t.Cleanup(done)
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", dbtest.Host, port, dbtest.PostgresUser, dbtest.PostgresPassword, name)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	pool := db
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	schema, err := os.ReadFile("../../../../sql/pgsql/t_sys_event.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	return db
}

// 先提交发送成功，再让等待行锁的回收器继续更新。
func TestPostgresResetRechecksStatus(t *testing.T) {
	db := newPostgresEventDB(t)
	var err error
	pool := db
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	old := time.Now().Add(-time.Hour)
	r := repo.NewOutboxRepo(db)
	if err = r.Insert(ctx, &model.SysEventOutbox{ID: 1, ServiceName: "s", EventID: "abc", Topic: "op", Status: model.OutboxStatusFetched, FetchTime: &old, FetchToken: "first"}); err != nil {
		t.Fatal(err)
	}
	writer, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Rollback() }()
	var pid int
	if err = writer.QueryRow("SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	ok, err := r.MarkSentSuccess(tx.WithContext(ctx, db, writer), 1, time.Now(), "first")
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
	if err = writer.Commit(); err != nil {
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

func TestPostgresInboxDlqRecovery(t *testing.T) {
	db := newPostgresEventDB(t)
	ctx := context.Background()
	dlq := repo.NewInboxDlqRepo(db)
	first := model.SysEventInboxDlq{ID: 1, ServiceName: "s", EventID: "one", Topic: "topic", Payload: "first"}
	if err := dlq.Insert(ctx, &first); err != nil {
		t.Fatal(err)
	}
	next := model.SysEventInboxDlq{ID: 1, ServiceName: "s", EventID: "two", Topic: "topic", Payload: "new"}
	if err := dlq.Insert(ctx, &next); err == nil {
		t.Fatal("不应吞掉无关主键冲突")
	}
	next.ID = 2
	next.EventID = first.EventID
	if err := dlq.Insert(ctx, &next); err != nil {
		t.Fatal(err)
	}
	check := func(revision int64, payload string) {
		t.Helper()
		rows, err := dlq.Fetch(ctx, "s", 10, time.Now())
		if err != nil || len(rows) != 1 || rows[0].ID != first.ID || rows[0].Revision != revision || rows[0].Payload != payload {
			t.Fatalf("死信状态不符 rows=%+v err=%v", rows, err)
		}
	}
	check(1, "first")
	if err := dbtest.SoftDelete(db, first.TableName(), first.ID); err != nil {
		t.Fatal(err)
	}
	if err := dlq.Insert(ctx, &next); err != nil {
		t.Fatal(err)
	}
	if err := dlq.DeleteReplayed(ctx, first.ID, 1); err != nil {
		t.Fatal(err)
	}
	check(2, "new")
}

func TestPostgresRetentionRechecksBothQueues(t *testing.T) {
	db := newPostgresEventDB(t)
	ctx := context.Background()
	old := time.Now().Add(-48 * time.Hour)
	cutoff := time.Now().Add(-24 * time.Hour)
	in, out := repo.NewInboxRepo(db), repo.NewOutboxRepo(db)
	for i := int64(1); i <= 2; i++ {
		id := fmt.Sprintf("e%d", i)
		if err := in.Insert(ctx, &model.SysEventInbox{ID: i, ServiceName: "svc", EventID: id, Topic: "orders", CreateTime: old}); err != nil {
			t.Fatal(err)
		}
		if err := out.Insert(ctx, &model.SysEventOutbox{ID: i, ServiceName: "svc", EventID: id, Topic: "orders", SentTime: &old, Status: model.OutboxStatusSentSuccess}); err != nil {
			t.Fatal(err)
		}
	}
	candidates, err := in.ListConsumedBefore(ctx, "svc", cutoff, 10)
	if err != nil || len(candidates) != 2 {
		t.Fatal(candidates, err)
	}
	sent, err := out.ListSentSuccessBefore(ctx, "svc", cutoff, 10)
	if err != nil || len(sent) != 2 {
		t.Fatal(sent, err)
	}
	if err := repo.NewInboxDlqRepo(db).Insert(ctx, &model.SysEventInboxDlq{ID: 11, ServiceName: "svc", EventID: "e1", Topic: "orders"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.NewOutboxDlqRepo(db).Insert(ctx, &model.SysEventOutboxDlq{ID: 12, ServiceName: "svc", EventOutboxID: 2}); err != nil {
		t.Fatal(err)
	}
	if n, err := in.DeleteConsumedBefore(ctx, "svc", cutoff, candidates); err != nil || n != 1 {
		t.Fatalf("收件箱清理行数=%d err=%v", n, err)
	}
	if n, err := out.DeleteSentSuccessBefore(ctx, "svc", cutoff, sent); err != nil || n != 1 {
		t.Fatalf("发件箱清理行数=%d err=%v", n, err)
	}
	if exists, err := in.Exists(ctx, "svc", "e1"); err != nil || !exists {
		t.Fatal(exists, err)
	}
	if rows, err := out.FindByIDs(ctx, sent); err != nil || len(rows) != 1 || rows[0].ID != 2 {
		t.Fatal(rows, err)
	}
}

func TestPostgresOutboxBatchRoundTrip(t *testing.T) {
	pool := newPostgresEventDB(t)
	r := repo.NewOutboxRepo(pool)
	rows := []model.SysEventOutbox{{ID: 81, ServiceName: "svc", EventID: "first", Topic: "test"}, {ID: 82, ServiceName: "svc", EventID: "second", Topic: "test"}}
	if err := r.UpdateBatch(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	rows[0].Payload = "updated"
	if err := r.UpdateBatch(t.Context(), rows[:1]); err != nil {
		t.Fatal(err)
	}
	got, err := r.FindByIDs(t.Context(), []int64{81})
	if err != nil || len(got) != 1 || got[0].Payload != "updated" || got[0].Status != model.OutboxStatusPending {
		t.Fatal(got, err)
	}
}
