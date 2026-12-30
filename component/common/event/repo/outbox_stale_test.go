package repo_test

import (
	"context"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
)

func TestOutboxDeletedDlqCannotBeRecreated(t *testing.T) {
	db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../../sql/mysql/t_sys_event.sql"))
	defer done()
	ctx := context.Background()
	out := repo.NewOutboxRepo(db)
	dlq := repo.NewOutboxDlqRepo(db)
	row := model.SysEventOutbox{ID: 1, EventID: "abc", Topic: "topic", Status: model.OutboxStatusSentFail, ServiceName: "s"}
	if err := out.Insert(ctx, &row); err != nil {
		t.Fatal(err)
	}
	entry := model.SysEventOutboxDlq{ID: 2, EventOutboxID: row.ID, ServiceName: "s", RetryCount: 2}
	if err := dlq.Insert(ctx, &entry); err != nil {
		t.Fatal(err)
	}
	results, err := dlq.Fetch(ctx, "s", 10, 3, time.Now())
	if err != nil || len(results) != 1 {
		t.Fatal(err, results)
	}
	stale := results[0]
	if err := dlq.DeleteWithOutboxSuccess(ctx, &row, &entry, time.Now(), out); err != nil {
		t.Fatal(err)
	}
	before, err := out.ListSentSuccessBefore(ctx, "s", time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	stale.RetryCount++
	if err := dlq.UpdateRetry(ctx, &stale, 2); err != nil {
		t.Fatal(err)
	}
	if err := dlq.Update(ctx, &stale); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.QueryRow("SELECT COUNT(*) FROM t_sys_event_outbox_dlq WHERE delete_time IS NULL").Scan(&count); err != nil {
		t.Fatal(err)
	}
	ready, err := dlq.Fetch(ctx, "s", 10, 3, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	after, err := out.ListSentSuccessBefore(ctx, "s", time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("retention eligible before=%v after=%v dlq rows=%d fetchable=%d", before, after, count, len(ready))
	if count != 0 || len(after) != 1 || len(before) != 1 || len(ready) != 0 {
		t.Error("stale update resurrected deleted DLQ")
	}
}
