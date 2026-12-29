package event

import (
	"context"
	"errors"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"gorm.io/gorm"
)

type sequentialIDs int64

func (i *sequentialIDs) NextID() (int64, error) {
	*i++
	return int64(*i), nil
}

func TestReceiverRejectsOuterTransactionBeforeAck(t *testing.T) {
	db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
	defer done()
	ctx := context.Background()
	in, dlq := repo.NewInboxRepo(db), repo.NewInboxDlqRepo(db)
	runner := tx.NewLocalRunner(db)
	ids := sequentialIDs(100)
	r := NewReceiver(in, dlq, runner, newTestLockFactory(t), newTestRedisService(t),
		cfg.Runtime{ServiceName: "s", InboxDlqMaxRetry: 0}, &ids)
	calls := 0
	handle := r.WrapHandler(func(context.Context, Event) error { calls++; return nil })
	msg := kafka.Message{Topic: "op", Value: []byte(`{"eventId":"outer","topic":"op","payload":"v"}`)}
	rollback := errors.New("rollback")
	err := runner.Run(ctx, func(tc context.Context) error {
		if result := handle(tc, msg); result != kafka.ConsumeRetryManaged || calls != 0 {
			t.Errorf("外层事务尚未提交，不可确认或执行业务: result=%v calls=%d", result, calls)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if ok, err := in.Exists(ctx, "s", "outer"); err != nil || ok {
		t.Fatalf("回滚后出现收件箱记录: ok=%t err=%v", ok, err)
	}
	var count int64
	if err := db.Model(&model.SysEventInboxDlq{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("事务边界错误不应消耗死信预算: rows=%d err=%v", count, err)
	}
	for range 2 {
		if result := handle(ctx, msg); result != kafka.AckOK() || calls != 1 {
			t.Fatalf("正常投递及重复确认: result=%v calls=%d", result, calls)
		}
	}
}

func TestReceiverOnlyConfirmsDurableFailures(t *testing.T) {
	for _, mode := range []string{"primary", "deleted", "session"} {
		t.Run(mode, func(t *testing.T) {
			db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
			defer done()
			ctx := context.Background()
			in, dlq := repo.NewInboxRepo(db), repo.NewInboxDlqRepo(db)
			seed := &model.SysEventInboxDlq{ID: 12, EventID: "other", ServiceName: "s", Topic: "op", Payload: "prior"}
			if mode == "deleted" {
				seed.ID = 1
				seed.EventID = "current"
			}
			if mode != "session" {
				if err := dlq.Insert(ctx, seed); err != nil {
					t.Fatal(err)
				}
				if mode == "deleted" {
					if err := db.Delete(seed).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			root := db
			if mode == "session" {
				root = db.Session(&gorm.Session{})
			}
			runner := tx.NewLocalRunner(root)
			ids := sequentialIDs(10)
			r := NewReceiver(in, dlq, runner, newTestLockFactory(t), newTestRedisService(t), cfg.Runtime{ServiceName: "s", InboxDlqMaxRetry: 0}, &ids)
			calls := 0
			handler := r.WrapHandler(func(context.Context, Event) error { calls++; return errors.New("failed") })
			msg := kafka.Message{Topic: "op", Value: []byte("{\"eventId\":\"current\",\"topic\":\"op\",\"payload\":\"value\"}")}
			result := handler(ctx, msg)
			seen, err := in.Exists(ctx, "s", "current")
			if err != nil || seen {
				t.Fatalf("业务失败后不应留下成功记录 seen=%v err=%v", seen, err)
			}
			switch mode {
			case "session":
				if result != kafka.ConsumeRetryManaged || handler(ctx, msg) != kafka.ConsumeRetryManaged || calls != 0 {
					t.Fatalf("未绑定事务时禁止执行或确认，结果=%v 调用=%d", result, calls)
				}
				if _, err := NewComponents(Deps{DB: db, TxExecutor: runner, IDGenerator: &ids}, Config{InboxEnabled: true}); !errors.Is(err, ErrTransactionMismatch) {
					t.Fatalf("错误接线应在启动时拒绝: %v", err)
				}
				return
			case "primary":
				if result != kafka.ConsumeRetryManaged {
					t.Fatalf("无关主键冲突不能确认: %v", result)
				}
				var other model.SysEventInboxDlq
				if err := db.First(&other, 12).Error; err != nil || other.EventID != "other" || other.Revision != 0 {
					t.Fatalf("其他死信被修改: %+v err=%v", other, err)
				}
				result = handler(ctx, msg)
			}
			var current model.SysEventInboxDlq
			if err := db.Where("event_id = ?", "current").First(&current).Error; err != nil || result != kafka.ConsumeOK || current.Payload != "value" {
				t.Fatalf("应在死信落库后确认，result=%v row=%+v err=%v", result, current, err)
			}
			if mode == "deleted" && (current.Revision != 1 || current.ID != seed.ID) {
				t.Fatalf("恢复死信时必须使旧版本失效: %+v", current)
			}
		})
	}
}
