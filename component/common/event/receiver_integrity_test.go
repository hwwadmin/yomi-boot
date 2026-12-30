package event

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/kafkaadapter"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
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
	handle := kafkaadapter.Wrap(r, func(context.Context, Event) error { calls++; return nil })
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
	if err := db.QueryRow("SELECT COUNT(*) FROM t_sys_event_inbox_dlq WHERE delete_time IS NULL").Scan(&count); err != nil || count != 0 {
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
					if err := dbtest.SoftDelete(db, seed.TableName(), seed.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			root := db
			if mode == "session" {
				root = dbtest.OtherPool(t)
			}
			runner := tx.NewLocalRunner(root)
			ids := sequentialIDs(10)
			r := NewReceiver(in, dlq, runner, newTestLockFactory(t), newTestRedisService(t), cfg.Runtime{ServiceName: "s", InboxDlqMaxRetry: 0}, &ids)
			calls := 0
			handler := kafkaadapter.Wrap(r, func(context.Context, Event) error { calls++; return errors.New("failed") })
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
				if err := dbtest.Read(db, &other, "delete_time IS NULL AND id=?", 12); err != nil || other.EventID != "other" || other.Revision != 0 {
					t.Fatalf("其他死信被修改: %+v err=%v", other, err)
				}
				result = handler(ctx, msg)
			}
			var current model.SysEventInboxDlq
			if err := dbtest.Read(db, &current, "delete_time IS NULL AND event_id = ?", "current"); err != nil || result != kafka.ConsumeOK || current.Payload != "value" {
				t.Fatalf("应在死信落库后确认，result=%v row=%+v err=%v", result, current, err)
			}
			if mode == "deleted" && (current.Revision != 1 || current.ID != seed.ID) {
				t.Fatalf("恢复死信时必须使旧版本失效: %+v", current)
			}
		})
	}
}

func TestInboxDlqUsesKafkaSourceTopic(t *testing.T) {
	db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
	defer done()
	ctx := context.Background()
	in, dlq := repo.NewInboxRepo(db), repo.NewInboxDlqRepo(db)
	ids := sequentialIDs(500)
	rt := cfg.Runtime{ServiceName: "orders", InboxDlqMaxRetry: 0, InboxDlqSize: 10}
	r := NewReceiver(in, dlq, tx.NewLocalRunner(db), newTestLockFactory(t), newTestRedisService(t), rt, &ids)
	var received Event
	h := kafkaadapter.Wrap(r, func(_ context.Context, e Event) error {
		received = e
		return errors.New("downstream unavailable")
	})
	msg := kafka.Message{Topic: "orders.v2", Value: []byte(`{"eventId":"order-1","topic":"orders.v1","payload":"abc"}`)}
	result := h(ctx, msg)
	sink := &stubPublisher{}
	d := NewInboxDlqHandler(rt, dlq, in, sink)
	if err := d.processDlq(ctx); err != nil {
		t.Fatal(err)
	}
	pending, err := dlq.Fetch(ctx, rt.ServiceName, 10, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := Event{EventID: "order-1", Topic: msg.Topic, Payload: "abc"}
	if result != kafka.ConsumeOK || received != want || sink.calls != 1 ||
		sink.topic != msg.Topic || sink.published != want || len(pending) != 0 {
		t.Fatalf("来源主题未贯穿消费与重投: result=%v received=%+v sink=%+v pending=%d", result, received, sink, len(pending))
	}
}

func TestReceiverRetryBudgetIsolatedAfterOffsetReuse(t *testing.T) {
	db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
	defer done()
	ctx := context.Background()
	in, dlq := repo.NewInboxRepo(db), repo.NewInboxDlqRepo(db)
	ids := sequentialIDs(600)
	rt := cfg.Runtime{ServiceName: "orders", InboxDlqMaxRetry: 1, InboxDlqSize: 10}
	r := NewReceiver(in, dlq, tx.NewLocalRunner(db), newTestLockFactory(t), newTestRedisService(t), rt, &ids)
	h := kafkaadapter.Wrap(r, func(ctx context.Context, e Event) error { return errors.New("downstream unavailable") })
	first := kafka.Message{Topic: "orders", Partition: 0, Offset: 0, Value: []byte(`{"eventId":"first","topic":"orders","payload":"A"}`)}
	next := first
	next.Value = []byte(`{"eventId":"second","topic":"orders","payload":"B"}`)
	a := h(ctx, first)
	b := h(ctx, next)
	rows, err := dlq.Fetch(ctx, rt.ServiceName, 10, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if a != kafka.ConsumeRetryManaged || b != kafka.ConsumeRetryManaged || len(rows) != 0 {
		t.Fatalf("不同事件不应共用额度: first=%v second=%v dead=%d", a, b, len(rows))
	}
	if h(ctx, first) != kafka.ConsumeOK || h(ctx, next) != kafka.ConsumeOK {
		t.Fatal("同一事件应累计计数，重置首条不应清除第二条")
	}
	next.Offset++
	if h(ctx, next) != kafka.ConsumeRetryManaged {
		t.Fatal("相同事件换位点后应重新获得重试额度")
	}
}
