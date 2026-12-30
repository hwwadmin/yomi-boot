package event

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	kg "github.com/segmentio/kafka-go"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/kafkaadapter"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/common/kafka/kafkatest"
	"github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/plugin"
)

type inboxSubscription struct {
	*plugin.Resource
	manager kafka.Manager
	config  kafka.ConsumerConfig
	handler kafka.ConsumeHandler
}

func (s *inboxSubscription) Start(ctx context.Context, g plugin.Tasks) error {
	return s.manager.Subscribe(ctx, g, "orders", s.config, s.handler)
}

// 在事务提交与 broker 提交之间注入中断。重建接收器和消费者，同一 offset 必须能安全重投。
func TestInboxRestartAfterBusinessCommit(t *testing.T) {
	db, finish := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
	defer finish()
	if _, err := db.Exec("CREATE TABLE order_effects (event_id VARCHAR(64) NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	client, cleanup := redistest.NewClient(t)
	defer cleanup()
	locks, err := distlock.NewFactory(client)
	if err != nil {
		t.Fatal(err)
	}
	const topic = "inbox-restart"
	broker := kafkatest.NewMockBroker(t, kafkatest.SeedTopics(1, topic))
	publisher := kafkatest.NewPublisher(t, broker)
	if err = publisher.PublishJSON(t.Context(), topic, "order", Event{EventID: "order", Topic: topic, Payload: "value"}); err != nil {
		t.Fatal(err)
	}
	if err = publisher.Close(); err != nil {
		t.Fatal(err)
	}
	probe := &kg.Client{Addr: kg.TCP(broker.Addr()), Timeout: 3 * time.Second}
	conf := broker.ConsumerConfig([]string{topic}, "order-recovery")
	var calls atomic.Int32
	for round, wantOffset := range []int64{-1, 1} {
		receiver := NewReceiver(repo.NewInboxRepo(db), repo.NewInboxDlqRepo(db), tx.NewLocalRunner(db), locks, redis.NewRedisHelper(client), cfg.Runtime{ServiceName: "orders"}, snowflake.MustNewGenerator(1))
		receive := kafkaadapter.Wrap(receiver, func(ctx context.Context, evt Event) error {
			calls.Add(1)
			txn, err := tx.Require(ctx, db)
			if err != nil {
				return err
			}
			_, err = txn.Exec("INSERT INTO order_effects (event_id) VALUES (?)", evt.EventID)
			return err
		})
		var runtime *app.Runtime
		var deliveries atomic.Int32
		sub := &inboxSubscription{Resource: &plugin.Resource{}, config: conf}
		sub.Open = func(ctx context.Context, _ plugin.Scope) error {
			m, err := kafka.NewConsumerManager(ctx, broker.ConsumerManagerConfig())
			if err != nil {
				return err
			}
			sub.manager = m
			sub.Release = m.CloseContext
			return nil
		}
		sub.handler = func(ctx context.Context, msg kafka.Message) kafka.ConsumeResult {
			deliveries.Add(1)
			outcome := receive(ctx, msg)
			runtime.RequestStop(nil)
			if msg.Offset != 0 || outcome != kafka.ConsumeOK {
				t.Errorf("round=%d delivered offset=%d outcome=%s", round, msg.Offset, outcome)
			}
			if round == 0 {
				return kafka.ConsumeRetryManaged
			}
			return outcome
		}
		b := app.New(app.Options{})
		if err = b.Use(plugin.Fixed("orders", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return sub }})); err != nil {
			t.Fatal(err)
		}
		runtime, err = b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		err = runtime.Run(ctx)
		cancel()
		if err != nil || deliveries.Load() != 1 {
			t.Fatalf("round=%d deliveries=%d err=%v", round, deliveries.Load(), err)
		}
		res, err := probe.OffsetFetch(t.Context(), &kg.OffsetFetchRequest{GroupID: conf.GroupID, Topics: map[string][]int{topic: {0}}})
		if err != nil || res.Error != nil || len(res.Topics[topic]) != 1 {
			t.Fatalf("offset probe: %+v %v", res, err)
		}
		part := res.Topics[topic][0]
		var inbox, effects int64
		if err = db.QueryRow("SELECT COUNT(*) FROM t_sys_event_inbox WHERE delete_time IS NULL").Scan(&inbox); err != nil {
			t.Fatal(err)
		}
		if err = db.QueryRow("SELECT COUNT(*) FROM order_effects WHERE 1=1 AND event_id = ?", "order").Scan(&effects); err != nil {
			t.Fatal(err)
		}
		t.Logf("round=%d offset=%d inbox=%d effects=%d calls=%d", round, part.CommittedOffset, inbox, effects, calls.Load())
		if part.Error != nil || part.CommittedOffset != wantOffset || calls.Load() != 1 || inbox != 1 || effects != 1 {
			t.Fatalf("unexpected recovery state, offset error=%v", part.Error)
		}
	}
}
