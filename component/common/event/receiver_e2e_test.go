package event

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/kafka/kafkatest"
	"github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	kg "github.com/segmentio/kafka-go"
	"gorm.io/gorm"
)

// TestReceiverCommittedOffsets 在真实 Kafka 上检查已提交位点和持久化结果。
func TestReceiverCommittedOffsets(t *testing.T) {
	for _, mode := range []string{"overlap", "budget", "case"} {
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
			r := NewReceiver(inbox, dlq, tx.NewLocalRunner(db), lock, redis.NewRedisHelper(client), rc, snowflake.MustNewGenerator(1))
			var called atomic.Int32
			rx := r.WrapHandler(func(ctx context.Context, evt Event) error {
				attempt := called.Add(1)
				if mode == "case" {
					return nil
				}
				if mode == "budget" && attempt == 1 {
					return context.DeadlineExceeded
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
				if err := db.Model(m).Count(&n).Error; err != nil {
					t.Fatal(err)
				}
				return n
			}
			if mode == "overlap" {
				if n := count(&model.SysEventInboxDlq{}); n != 1 {
					t.Fatalf("expected 1 dlq, got %d", n)
				}
				// 延迟旧版本的删除，强制新消息先失败并完成位点提交。
				if err := db.Callback().Delete().Before("gorm:begin_transaction").Register("test:wait-for-replay", func(*gorm.DB) { awaitCommit(2) }); err != nil {
					t.Fatal(err)
				}
				replay := NewInboxDlqHandler(rc, dlq, inbox, pub)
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
			wantCalls := int32(2)
			if mode == "budget" {
				wantCalls = 3
			}
			if d != 1 || n != 0 || called.Load() != wantCalls {
				t.Error("消费次数或死信记录数不符")
			}
		})
	}
}
