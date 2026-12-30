package event

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kg "github.com/segmentio/kafka-go"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/kafkaadapter"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/common/kafka/kafkatest"
	"github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
)

// TestReceiverCommittedOffsets 在真实 Kafka 上检查已提交位点和持久化结果。
func TestReceiverCommittedOffsets(t *testing.T) {
	for _, mode := range []string{"overlap", "budget", "case", "id-panic"} {
		t.Run(mode, func(t *testing.T) {
			db, finish := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
			defer finish()
			client, cleanup := redistest.NewClient(t)
			defer cleanup()
			lock, err := distlock.NewFactory(client)
			if err != nil {
				t.Fatal(err)
			}
			topic := "inbox-" + mode
			broker := kafkatest.NewMockBroker(t, kafkatest.SeedTopics(1, topic))
			pub := kafkatest.NewPublisher(t, broker)
			defer func() {
				if err := pub.Close(); err != nil {
					t.Error(err)
				}
			}()
			cons := kafkatest.NewConsumerManager(t, broker)
			defer func() {
				if err := cons.Close(); err != nil {
					t.Error(err)
				}
			}()
			conf := broker.ConsumerConfig([]string{topic}, "group-"+topic)
			rc := cfg.Runtime{ServiceName: "example", InboxDlqMaxRetry: 0, InboxDlqSize: 2}
			if mode == "budget" {
				n := 1
				conf.MaxHandlerRetries = &n
				rc.InboxDlqMaxRetry = n
			}
			inbox, dlq := repo.NewInboxRepo(db), repo.NewInboxDlqRepo(db)
			ids := snowflake.MustNewGenerator(1)
			fault := &panicOnceIDs{}
			if mode == "id-panic" {
				zero := 0
				conf.MaxHandlerRetries = &zero
				rc.InboxDlqMaxRetry = 3
				ids = fault
			}
			r := NewReceiver(inbox, dlq, tx.NewLocalRunner(db), lock, redis.NewRedisHelper(client), rc, ids)
			var called atomic.Int32
			rx := kafkaadapter.Wrap(r, func(ctx context.Context, evt Event) error {
				attempt := called.Add(1)
				if mode == "case" || mode == "id-panic" {
					return nil
				}
				if mode == "budget" && attempt == 1 {
					child, stop := context.WithTimeout(ctx, time.Millisecond)
					defer stop()
					<-child.Done()
					return fmt.Errorf("业务查询超时: %w", child.Err())
				}
				return fmt.Errorf("failed work")
			})
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			if err := cons.Start(ctx, mode, conf, rx); err != nil {
				t.Fatal(err)
			}
			send := func(id string) {
				if err := pub.PublishJSON(ctx, topic, id, Event{EventID: id, Topic: topic, Payload: "value"}); err != nil {
					t.Fatal(err)
				}
			}
			probe := &kg.Client{Addr: kg.TCP(broker.Addr()), Timeout: 3 * time.Second}
			awaitCommit := func(min int64) {
				t.Helper()
				for {
					res, err := probe.OffsetFetch(ctx, &kg.OffsetFetchRequest{GroupID: conf.GroupID, Topics: map[string][]int{topic: {0}}})
					if err == nil && res.Error == nil && len(res.Topics[topic]) == 1 {
						part := res.Topics[topic][0]
						if part.Error == nil && part.CommittedOffset >= min {
							t.Logf("Kafka group=%s partition=0 committed=%d", conf.GroupID, part.CommittedOffset)
							return
						}
					}
					select {
					case <-ctx.Done():
						t.Fatalf("expected commit >= %d, last probe error=%v", min, err)
					case <-time.After(25 * time.Millisecond):
					}
				}
			}
			send("OrderA")
			if mode == "case" {
				send("ordera")
				awaitCommit(2)
			} else {
				awaitCommit(1)
			}
			count := func(m any) int64 {
				var n int64
				if err := db.QueryRow("SELECT COUNT(*) FROM " + m.(interface{ TableName() string }).TableName() + " WHERE delete_time IS NULL").Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			if mode == "overlap" {
				if n := count(&model.SysEventInboxDlq{}); n != 1 {
					t.Fatalf("expected 1 dlq, got %d", n)
				}
				// 延迟旧版本的删除，强制新消息先失败并完成位点提交。
				dbtest.BeforeSQL(db, func(ctx context.Context, q string) error {
					if !strings.HasPrefix(q, "DELETE ") {
						return nil
					}
					awaitCommit(2)
					return nil
				})
				replay := NewInboxDlqHandler(rc, dlq, inbox, kafkaadapter.Transport{Sender: pub})
				if err := replay.processDlq(ctx); err != nil {
					t.Fatal(err)
				}
			}
			n, d := count(&model.SysEventInbox{}), count(&model.SysEventInboxDlq{})
			t.Logf("mode=%s business calls=%d inbox=%d dlq=%d", mode, called.Load(), n, d)
			if mode == "case" {
				if called.Load() != 2 || n != 2 || d != 0 {
					t.Error("大小写不同的事件应分别消费")
				}
				return
			}
			if mode == "id-panic" {
				if fault.attempts.Load() != 2 || called.Load() != 1 || n != 1 || d != 0 {
					t.Fatalf("依赖 panic 后应先重试再提交，ID 生成次数 %d", fault.attempts.Load())
				}
				return
			}
			// budget 首次业务子请求超时消耗一次机会，下一次失败后必须进入死信。
			wantCalls := int32(2)
			if d != 1 || n != 0 || called.Load() != wantCalls {
				t.Error("消费次数或死信记录数不符")
			}
		})
	}
}

type panicOnceIDs struct{ attempts atomic.Int32 }

func (g *panicOnceIDs) NextID() (int64, error) {
	if g.attempts.Add(1) == 1 {
		panic("generator unavailable")
	}
	return 99, nil
}

// 仅在真实 Kafka 确认后触发停机，用于覆盖确认到 MySQL 清理之间的窗口。
type cancelAfterAckPublisher struct {
	wire.Transport
	cancel context.CancelFunc
	sent   int
}

func (p *cancelAfterAckPublisher) Send(ctx context.Context, evt wire.Event) error {
	if err := p.Transport.Send(ctx, evt); err != nil {
		return err
	}
	p.sent++
	p.cancel()
	return nil
}

func TestInboxDlqCompletesAfterAckOnShutdown(t *testing.T) {
	db, done := dbtest.New(t, dbtest.WithSQLFiles("../../../sql/mysql/t_sys_event.sql"))
	defer done()
	topic := "inbox-shutdown"
	b := kafkatest.NewMockBroker(t, kafkatest.SeedTopics(1, topic))
	pub := kafkatest.NewPublisher(t, b)
	if err := kafka.RequireBrokerAck(pub); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	first, stop := context.WithCancel(ctx)
	defer stop()
	sink := &cancelAfterAckPublisher{Transport: kafkaadapter.Transport{Sender: pub}, cancel: stop}
	dead := repo.NewInboxDlqRepo(db)
	seed := model.SysEventInboxDlq{ID: 11, ServiceName: "s", EventID: "same-event", Topic: topic, Payload: "value"}
	if err := dead.Insert(ctx, &seed); err != nil {
		t.Fatal(err)
	}
	h := NewInboxDlqHandler(cfg.Runtime{ServiceName: "s", InboxDlqSize: 5}, dead, repo.NewInboxRepo(db), sink)
	if err := h.processDlq(first); err != nil {
		t.Fatal(err)
	}
	pending, err := dead.Fetch(ctx, "s", 10, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.processDlq(ctx); err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 || sink.sent != 1 {
		t.Fatalf("已确认的消息不应再次重投: dead=%d sent=%d", len(pending), sink.sent)
	}
	reader := b.NewReader(kg.ReaderConfig{Topic: topic})
	defer func() { _ = reader.Close() }()
	m, err := reader.ReadMessage(ctx)
	if err != nil || string(m.Key) != seed.EventID {
		t.Fatalf("实际消息不符: key=%s err=%v", m.Key, err)
	}
}
