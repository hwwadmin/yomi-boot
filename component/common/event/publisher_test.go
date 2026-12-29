// Package event 的发件箱事件发布器测试
//
// @author zwei
package event

import (
	"context"
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db"
	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake/snowflaketest"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"

	"gorm.io/gorm"
)

func TestPublisherRequiresMatchingTransaction(t *testing.T) {
	conn, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
	defer done()
	ids := sequentialIDs(100)
	pub := NewPublisher(repo.NewOutboxRepo(conn), cfg.Runtime{ServiceName: "svc"}, &ids, enums.MySQL)
	ctx := context.Background()
	evt := Event{EventID: "rollback", Topic: "orders"}
	if err := pub.PublishInTx(ctx, evt); !errors.Is(err, ErrTransactionMismatch) {
		t.Fatalf("裸上下文不能用于事务发布: %v", err)
	}
	if err := pub.Publish(tx.WithContext(ctx, conn, conn), evt); !errors.Is(err, ErrTransactionMismatch) {
		t.Fatalf("不能将连接池作为事务绑定: %v", err)
	}
	wrong := tx.NewLocalRunner(conn.Session(&gorm.Session{}))
	if err := wrong.Run(ctx, func(c context.Context) error { return pub.Publish(c, evt) }); !errors.Is(err, ErrTransactionMismatch) {
		t.Fatalf("错配的业务事务不应退回独立发布: %v", err)
	}
	abort := errors.New("rollback")
	err := tx.NewLocalRunner(conn).Run(ctx, func(c context.Context) error {
		if err := pub.PublishInTx(c, evt); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	var n int64
	if err := conn.Model(&model.SysEventOutbox{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("回滚后残留发件箱记录=%d err=%v", n, err)
	}
	if err := pub.Publish(ctx, evt); err != nil {
		t.Fatalf("独立发布应继续可用: %v", err)
	}
}

func TestPublisherDistinguishesPrimaryConflictAndDeletedEvent(t *testing.T) {
	conn, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
	defer done()
	ctx := context.Background()
	ids := sequentialIDs(100)
	p := NewPublisher(repo.NewOutboxRepo(conn), cfg.Runtime{ServiceName: "svc"}, &ids, enums.MySQL)
	a := Event{EventID: "A", Topic: "orders"}
	if err := p.Publish(ctx, a); err != nil {
		t.Fatal(err)
	}
	ids = 100
	if err := p.Publish(ctx, Event{EventID: "B", Topic: "orders"}); !db.IsDuplicateKey(err, enums.MySQL) || errors.Is(err, ErrDuplicatePublish) {
		t.Fatalf("事件 B 的内部主键冲突应保留原始数据库错误: %v", err)
	}
	if err := conn.Delete(&model.SysEventOutbox{}, 101).Error; err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(ctx, a); err == nil || errors.Is(err, ErrDuplicatePublish) {
		t.Fatalf("软删除记录不能证明事件已发布: %v", err)
	}
}

// TestPublisherPublish 验证事件写入发件箱与参数校验
func TestPublisherPublish(t *testing.T) {
	gormDB, cleanup := dbtest.New(t, dbtest.WithTables(model.SysEventOutbox{}))
	defer cleanup()

	p := NewPublisher(
		repo.NewOutboxRepo(gormDB),
		cfg.Runtime{ServiceName: "svc"},
		snowflaketest.NewTestGenerator(),
		enums.MySQL,
	)
	ctx := context.Background()

	if err := p.Publish(ctx, Event{EventID: "event-1", Topic: "topic", Payload: "payload-1"}); err != nil {
		t.Fatalf("发布事件失败: %v", err)
	}
	var stored model.SysEventOutbox
	if err := gormDB.First(&stored, "event_id = ?", "event-1").Error; err != nil {
		t.Fatalf("查询发件箱失败: %v", err)
	}
	if stored.ServiceName != "svc" || stored.Topic != "topic" || stored.Payload != "payload-1" {
		t.Fatalf("发件箱字段不符: %+v", stored)
	}
	if stored.Status != model.OutboxStatusPending || stored.ID == 0 {
		t.Fatalf("新事件应为 PENDING 且带雪花 ID: %+v", stored)
	}

	if err := p.Publish(ctx, Event{Topic: "topic"}); !errors.Is(err, ErrEventInvalid) {
		t.Fatalf("空 eventId 应返回 ErrEventInvalid，实际 %v", err)
	}
	if err := p.Publish(ctx, Event{EventID: "event-2"}); !errors.Is(err, ErrEventInvalid) {
		t.Fatalf("空 topic 应返回 ErrEventInvalid，实际 %v", err)
	}
	if err := p.Publish(ctx, Event{EventID: strings.Repeat("e", maxEventIDLen+1), Topic: "topic"}); !errors.Is(err, ErrEventInvalid) {
		t.Fatalf("超长 eventId 应返回 ErrEventInvalid，实际 %v", err)
	}
	if err := p.Publish(ctx, Event{EventID: "event-len", Topic: strings.Repeat("t", maxTopicLen+1)}); !errors.Is(err, ErrEventInvalid) {
		t.Fatalf("超长 topic 应返回 ErrEventInvalid，实际 %v", err)
	}
	if err := p.Publish(ctx, Event{
		EventID: strings.Repeat("e", maxEventIDLen),
		Topic:   strings.Repeat("t", maxTopicLen),
		Payload: "payload-len",
	}); err != nil {
		t.Fatalf("列宽上限内的事件应能发布: %v", err)
	}
}

// TestPublisherPublishDuplicate 验证同一服务下重复 eventId 返回 ErrDuplicatePublish
func TestPublisherPublishDuplicate(t *testing.T) {
	gormDB, cleanup := dbtest.New(t,
		dbtest.WithTables(model.SysEventOutbox{}),
		dbtest.WithSQL("ALTER TABLE t_sys_event_outbox ADD UNIQUE KEY uk_outbox_svc_event (service_name, event_id)"),
	)
	defer cleanup()

	p := NewPublisher(
		repo.NewOutboxRepo(gormDB),
		cfg.Runtime{ServiceName: "svc"},
		snowflaketest.NewTestGenerator(),
		enums.MySQL,
	)
	ctx := context.Background()
	evt := Event{EventID: "event-1", Topic: "topic"}
	if err := p.Publish(ctx, evt); err != nil {
		t.Fatalf("首次发布失败: %v", err)
	}
	if err := p.Publish(ctx, evt); !errors.Is(err, ErrDuplicatePublish) {
		t.Fatalf("重复发布应返回 ErrDuplicatePublish，实际 %v", err)
	}
}

// TestPublisherPublishIDGenFailure 验证 ID 生成失败时错误透传
func TestPublisherPublishIDGenFailure(t *testing.T) {
	gormDB, cleanup := dbtest.New(t, dbtest.WithTables(model.SysEventOutbox{}))
	defer cleanup()

	p := NewPublisher(
		repo.NewOutboxRepo(gormDB),
		cfg.Runtime{ServiceName: "svc"},
		errIDGen{err: errTestPublish},
		enums.MySQL,
	)
	if err := p.Publish(context.Background(), Event{EventID: "event-1", Topic: "topic"}); err == nil {
		t.Fatal("ID 生成失败应返回错误")
	}
}
