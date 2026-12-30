// Package repo 的收件箱仓储测试
//
// @author zwei
package repo_test

import (
	"context"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
)

// TestInboxRepoListConsumedBefore 验证只返回已过保留期且无死信引用的收件箱记录
func TestInboxRepoListConsumedBefore(t *testing.T) {
	poolDB, cleanup := dbtest.New(t,
		dbtest.WithSQLFiles("../../../../sql/mysql/t_sys_event.sql"),
	)
	defer cleanup()

	oldTime := time.Now().Add(-40 * 24 * time.Hour)
	recentTime := time.Now().Add(-24 * time.Hour)
	rows := []model.SysEventInbox{
		{ServiceName: "svc", EventID: "event-1", Topic: "topic"},
		{ServiceName: "svc", EventID: "event-2", Topic: "topic"},
		{ServiceName: "svc", EventID: "event-3", Topic: "topic"},
	}
	rows[0].CreateTime = oldTime
	rows[1].CreateTime = recentTime
	rows[2].CreateTime = oldTime
	for i := range rows {
		rows[i].ID = int64(i + 1)
	}
	if err := dbtest.Insert(poolDB, &rows); err != nil {
		t.Fatalf("初始化收件箱数据失败: %v", err)
	}
	dlq := &model.SysEventInboxDlq{ServiceName: "svc", EventID: "event-3", Topic: "topic", ErrorMsg: "failed"}
	dlq.ID = 100
	if err := dbtest.Insert(poolDB, dlq); err != nil {
		t.Fatalf("初始化死信数据失败: %v", err)
	}

	r := repo.NewInboxRepo(poolDB)
	ids, err := r.ListConsumedBefore(context.Background(), "svc", time.Now().Add(-30*24*time.Hour), 100)
	if err != nil {
		t.Fatalf("查询可清理收件箱记录失败: %v", err)
	}
	if len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("期望只返回 event-1，实际 %v", ids)
	}
	if got, err := r.ListConsumedBefore(context.Background(), "svc", time.Now(), 0); err != nil || got != nil {
		t.Fatalf("limit<=0 应返回空，实际 ids=%v err=%v", got, err)
	}
}

// TestInboxRepoInsertAndExists 验证插入与事件存在性判断
func TestInboxRepoInsertAndExists(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQLFiles("../../../../sql/mysql/t_sys_event.sql"))
	defer cleanup()
	// 生产表由调用方分配主键。这里额外覆盖启用自增主键时的 ID 回填。
	if _, err := poolDB.Exec("ALTER TABLE t_sys_event_inbox MODIFY id BIGINT NOT NULL AUTO_INCREMENT"); err != nil {
		t.Fatal(err)
	}

	r := repo.NewInboxRepo(poolDB)
	row := model.SysEventInbox{ServiceName: "svc", EventID: "event-1", Topic: "topic"}
	if err := r.Insert(context.Background(), &row); err != nil {
		t.Fatalf("插入收件箱记录失败: %v", err)
	}
	if row.ID == 0 {
		t.Fatalf("插入后主键应回填: %d", row.ID)
	}

	if exists, err := r.Exists(context.Background(), "svc", "event-1"); err != nil || !exists {
		t.Fatalf("已插入事件应存在: exists=%v err=%v", exists, err)
	}
	if exists, err := r.Exists(context.Background(), "svc", "event-2"); err != nil || exists {
		t.Fatalf("未插入事件不应存在: exists=%v err=%v", exists, err)
	}
	if exists, err := r.Exists(context.Background(), "other", "event-1"); err != nil || exists {
		t.Fatalf("其他服务下事件不应存在: exists=%v err=%v", exists, err)
	}
	if exists, err := r.Exists(context.Background(), "", "event-1"); err != nil || exists {
		t.Fatalf("空服务名应直接返回 false: exists=%v err=%v", exists, err)
	}
	if exists, err := r.Exists(context.Background(), "svc", ""); err != nil || exists {
		t.Fatalf("空事件 ID 应直接返回 false: exists=%v err=%v", exists, err)
	}
}

func TestInboxRepoRejectsLegacyCaseMismatch(t *testing.T) {
	db, cleanup := dbtest.New(t, dbtest.WithSQLFiles("../../../../sql/mysql/t_sys_event.sql"))
	defer cleanup()
	if _, err := db.Exec("ALTER TABLE t_sys_event_inbox CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	r := repo.NewInboxRepo(db)
	ctx := context.Background()
	if err := r.Insert(ctx, &model.SysEventInbox{ID: 1, ServiceName: "s", EventID: "OrderA", Topic: "op"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Exists(ctx, "s", "ordera"); ok || err == nil {
		t.Fatalf("旧表匹配到了其他事件，不应确认消费，exists=%v err=%v", ok, err)
	}
}
