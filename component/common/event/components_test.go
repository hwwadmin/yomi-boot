// Package event 的组件装配测试
//
// @author zwei
package event

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/outbox"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	yomikafka "github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/common/kafka/kafkatest"
	yomiredis "github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake/snowflaketest"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// stubDistLockFactory 永不实际取锁的分布式锁工厂桩（仅用于启动前置校验路径）
type stubDistLockFactory struct{}

// GetLock 返回 nil 锁
func (stubDistLockFactory) GetLock(string, ...distlock.LockOption) distlock.Lock { return nil }

// passthroughExecutor 直接执行事务函数的执行器桩
type passthroughExecutor struct{}

// Run 直接执行事务函数
func (passthroughExecutor) Run(_ context.Context, fn func(ctx context.Context) error) error {
	return fn(context.Background())
}

// InTx 恒返回 false
func (passthroughExecutor) InTx(context.Context) bool { return false }

// RunAutonomous 直接执行事务函数
func (passthroughExecutor) RunAutonomous(_ context.Context, _ time.Duration, fn func(ctx context.Context) error) error {
	return fn(context.Background())
}

// newDeadDB 构造一个必然连接失败的 gorm 客户端，用于触发数据库错误路径
func newDeadDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(mysql.New(mysql.Config{
		DSN:                       "root@tcp(127.0.0.1:1)/dead",
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		Logger:                 gormlogger.Default.LogMode(gormlogger.Silent),
		DisableAutomaticPing:   true,
		SkipDefaultTransaction: true,
	})
	if err != nil {
		t.Fatalf("构造失效数据库失败: %v", err)
	}
	return db
}

// newTestLockFactory 启动临时 Redis 并构建分布式锁工厂
func newTestLockFactory(t *testing.T) distlock.DistLockFactory {
	t.Helper()
	client, cleanup := redistest.NewClient(t)
	t.Cleanup(cleanup)
	factory, err := distlock.NewFactory(client)
	if err != nil {
		t.Fatalf("创建分布式锁工厂失败: %v", err)
	}
	return factory
}

// newTestRedisService 启动临时 Redis 并返回常用读写服务
func newTestRedisService(t *testing.T) yomiredis.RedisService {
	t.Helper()
	client, cleanup := redistest.NewClient(t)
	t.Cleanup(cleanup)
	return yomiredis.NewRedisHelper(client)
}

func TestEventRejectsKafkaWithoutBrokerAcknowledgements(t *testing.T) {
	ctx := context.Background()
	broker := kafkatest.NewMockBroker(t)
	cfgPub := broker.PublisherConfig()
	zero := 0
	cfgPub.RequiredAcks = &zero
	pub, err := yomikafka.NewPublisher(ctx, cfgPub)
	if err != nil {
		t.Fatalf("普通发布应允许零确认: %v", err)
	}
	defer func() { _ = pub.Close() }()
	conn := newDeadDB(t) // 任何 SQL 或后台任务开始之前应完成校验
	deps := Deps{DB: conn, TxExecutor: passthroughExecutor{}, KafkaPublisher: pub, IDGenerator: snowflaketest.NewTestGenerator()}
	for _, c := range []Config{{OutboxEnabled: true}, {InboxEnabled: true}} {
		if _, err := NewComponents(deps, c); !errors.Is(err, yomikafka.ErrBrokerAckRequired) {
			t.Fatalf("事件组件不能使用零确认: %v", err)
		}
	}
	runtime := cfg.Runtime{ServiceName: "test"}
	r := repo.NewOutboxRepo(conn)
	dlq := outbox.NewDlqHandler(runtime, r, repo.NewOutboxDlqRepo(conn), pub, deps.TxExecutor, deps.IDGenerator)
	if p, err := outbox.NewProcessor(runtime, r, dlq, pub, deps.TxExecutor, ctx); !errors.Is(err, yomikafka.ErrBrokerAckRequired) {
		if p != nil {
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
		}
		t.Fatalf("直接创建 Processor 应拒绝零确认: %v", err)
	}
	in := NewInboxDlqHandler(runtime, repo.NewInboxDlqRepo(conn), repo.NewInboxRepo(conn), pub)
	for _, start := range []func(context.Context, distlock.DistLockFactory) error{dlq.Start, in.Start} {
		if err := start(ctx, nil); !errors.Is(err, yomikafka.ErrBrokerAckRequired) {
			t.Fatalf("死信重投应拒绝零确认: %v", err)
		}
	}
}

// TestNewComponentsValidation 覆盖装配阶段的依赖校验分支
func TestNewComponentsValidation(t *testing.T) {
	gormDB, cleanup := dbtest.New(t,
		dbtest.WithTables(modelSysEventTables()...),
	)
	defer cleanup()

	pub := &stubPublisher{}
	executor := passthroughExecutor{}
	idGen := snowflaketest.NewTestGenerator()
	factory := newTestLockFactory(t)
	redisSvc := newTestRedisService(t)

	buildDeps := func(mutate func(*Deps)) Deps {
		deps := Deps{
			DB:              gormDB,
			TxExecutor:      executor,
			KafkaPublisher:  pub,
			DistLockFactory: factory,
			Redis:           redisSvc,
			IDGenerator:     idGen,
			DbType:          enums.MySQL,
			AppName:         "app",
		}
		mutate(&deps)
		return deps
	}

	if _, err := NewComponents(buildDeps(func(d *Deps) {}), Config{}); err == nil {
		t.Fatal("发布侧与消费侧均未启用应返回错误")
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) { d.DB = nil }), Config{OutboxEnabled: true}); err == nil {
		t.Fatal("数据库缺失应返回错误")
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) { d.TxExecutor = nil }), Config{OutboxEnabled: true}); err == nil {
		t.Fatal("事务执行器缺失应返回错误")
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) { d.IDGenerator = nil }), Config{OutboxEnabled: true}); err == nil {
		t.Fatal("ID 生成器缺失应返回错误")
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) { d.KafkaPublisher = nil }), Config{OutboxEnabled: true}); err == nil {
		t.Fatal("发布侧启用但 Kafka 发布者缺失应返回错误")
	}
	for _, cfg := range []Config{{OutboxEnabled: true}, {InboxEnabled: true}} {
		unknown := buildDeps(func(d *Deps) { d.KafkaPublisher = edgePublisher{} })
		if _, err := NewComponents(unknown, cfg); !errors.Is(err, yomikafka.ErrBrokerAckRequired) {
			t.Fatalf("不能确认投递保证时应拒绝启动: %v", err)
		}
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) { d.KafkaPublisher = nil }), Config{InboxEnabled: true, InboxReplay: ReplayRequired}); err == nil {
		t.Fatal("required replay without publisher")
	}
	both, err := NewComponents(buildDeps(func(*Deps) {}), Config{OutboxEnabled: true, InboxEnabled: true, InboxReplay: ReplayOff})
	if err != nil {
		t.Fatal(err)
	}
	if both.Publisher == nil || both.Receiver == nil || both.inboxDlqHandler != nil {
		t.Fatal("off must only disable inbox replay")
	}
	if err := both.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) { d.DistLockFactory = nil }), Config{InboxEnabled: true}); err == nil {
		t.Fatal("消费侧启用但分布式锁工厂缺失应返回错误")
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) { d.Redis = nil }), Config{InboxEnabled: true}); err == nil {
		t.Fatal("消费侧启用但 Redis 服务缺失应返回错误")
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) {
		d.AppName = strings.Repeat("名", maxServiceNameLen+1)
	}), Config{InboxEnabled: true}); err == nil {
		t.Fatal("app.name 回退后的服务名超过 100 个字符应返回错误")
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) {}), Config{
		OutboxEnabled: true,
		ServiceName:   strings.Repeat("a", maxServiceNameLen+1),
	}); err == nil {
		t.Fatal("配置的服务名超过 100 个字符应返回错误")
	}
	if _, err := NewComponents(buildDeps(func(d *Deps) {
		d.AppName = strings.Repeat("名", maxServiceNameLen+1)
	}), Config{
		OutboxEnabled: true,
		ServiceName:   strings.Repeat("a", maxServiceNameLen),
	}); err != nil {
		t.Fatalf("显式服务名在列宽内应忽略超长 app.name: %v", err)
	}
}

// TestNewComponentsAndClose 验证按开关装配出全部子组件并可安全关闭
func TestNewComponentsAndClose(t *testing.T) {
	gormDB, cleanup := dbtest.New(t, dbtest.WithTables(modelSysEventTables()...))
	defer cleanup()

	c, err := NewComponents(
		Deps{
			DB:              gormDB,
			TxExecutor:      passthroughExecutor{},
			KafkaPublisher:  &stubPublisher{},
			DistLockFactory: newTestLockFactory(t),
			Redis:           newTestRedisService(t),
			IDGenerator:     snowflaketest.NewTestGenerator(),
			DbType:          enums.MySQL,
			AppName:         "app",
		},
		Config{
			OutboxEnabled:            true,
			InboxEnabled:             true,
			OutboxCleanupEnabled:     true,
			InboxCleanupEnabled:      true,
			FetchTimeoutMinutes:      5,
			OutboxDlqFrequencyMS:     1000,
			InboxDlqFrequencyMS:      1000,
			OutboxCleanupFrequencyMS: 1000,
			InboxCleanupFrequencyMS:  1000,
		},
	)
	if err != nil {
		t.Fatalf("装配事件组件失败: %v", err)
	}
	if c.Publisher == nil || c.Receiver == nil || c.NormalReceiver == nil {
		t.Fatal("发布侧与消费侧组件均应装配完成")
	}
	if c.retentionCleaner == nil {
		t.Fatal("启用清理后应装配过期数据清理器")
	}

	// 发布侧已启用时 DLQ 重置委托生效（from>to 触发仓储校验错误）
	if _, err := c.ResetDlqRetryCountInTimeRange(context.Background(), time.Now(), time.Now().Add(-time.Hour)); err == nil {
		t.Fatal("时间范围非法应返回错误")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("关闭事件组件失败: %v", err)
	}
	// 重复关闭应保持幂等
	if err := c.Close(); err != nil {
		t.Fatalf("重复关闭事件组件失败: %v", err)
	}
}

// TestComponentsResetDlqRequiresOutbox 验证发布侧未启用时无 DLQ 能力
func TestComponentsResetDlqRequiresOutbox(t *testing.T) {
	gormDB, cleanup := dbtest.New(t, dbtest.WithTables(modelSysEventTables()...))
	defer cleanup()

	c, err := NewComponents(
		Deps{
			DB:              gormDB,
			TxExecutor:      passthroughExecutor{},
			KafkaPublisher:  &stubPublisher{},
			DistLockFactory: newTestLockFactory(t),
			Redis:           newTestRedisService(t),
			IDGenerator:     snowflaketest.NewTestGenerator(),
			DbType:          enums.MySQL,
			AppName:         "app",
		},
		Config{InboxEnabled: true},
	)
	if err != nil {
		t.Fatalf("装配事件组件失败: %v", err)
	}
	if _, err := c.ResetDlqRetryCountInTimeRange(context.Background(), time.Now(), time.Now()); err == nil {
		t.Fatal("发布侧未启用时应返回错误")
	}
}

// TestComponentsStartRequiresFactory 验证后台任务启动前校验分布式锁工厂
func TestComponentsStartRequiresFactory(t *testing.T) {
	gormDB, cleanup := dbtest.New(t, dbtest.WithTables(modelSysEventTables()...))
	defer cleanup()

	c, err := NewComponents(
		Deps{
			DB:             gormDB,
			TxExecutor:     passthroughExecutor{},
			KafkaPublisher: &stubPublisher{},
			IDGenerator:    snowflaketest.NewTestGenerator(),
			DbType:         enums.MySQL,
			AppName:        "app",
		},
		Config{OutboxEnabled: true},
	)
	if err != nil {
		t.Fatalf("装配事件组件失败: %v", err)
	}
	if err := c.Start(context.Background()); err == nil {
		t.Fatal("缺少分布式锁工厂时启动应返回错误")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("关闭事件组件失败: %v", err)
	}
}

// TestNewAndStartFailureClosesComponents 验证启动失败时释放已创建资源
func TestNewAndStartFailureClosesComponents(t *testing.T) {
	gormDB, cleanup := dbtest.New(t, dbtest.WithTables(modelSysEventTables()...))
	defer cleanup()

	c, err := NewAndStart(
		Deps{
			DB:             gormDB,
			TxExecutor:     passthroughExecutor{},
			KafkaPublisher: &stubPublisher{},
			IDGenerator:    snowflaketest.NewTestGenerator(),
			DbType:         enums.MySQL,
			AppName:        "app",
		},
		Config{OutboxEnabled: true},
	)
	if err == nil {
		_ = c.Close()
		t.Fatal("缺少分布式锁工厂时启动应失败")
	}
	if c != nil {
		t.Fatal("启动失败应返回 nil 组件")
	}
}

// TestNewAndStartSuccessRunsOutboxPipeline 验证创建并启动成功时返回运行中的组件：
// 发布一条事件后，后台抓取-发送流水线应把它推送到 Kafka 并回写发送成功
func TestNewAndStartSuccessRunsOutboxPipeline(t *testing.T) {
	gormDB, cleanup := dbtest.New(t, dbtest.WithTables(modelSysEventTables()...))
	defer cleanup()

	pub := &stubPublisher{}
	c, err := NewAndStart(
		Deps{
			DB:              gormDB,
			TxExecutor:      passthroughExecutor{},
			KafkaPublisher:  pub,
			DistLockFactory: newTestLockFactory(t),
			IDGenerator:     snowflaketest.NewTestGenerator(),
			DbType:          enums.MySQL,
			AppName:         "app",
		},
		Config{
			OutboxEnabled:    true,
			FetchFrequencyMS: 50,
		},
	)
	if err != nil {
		t.Fatalf("创建并启动事件组件失败: %v", err)
	}
	if c == nil {
		t.Fatal("启动成功应返回组件实例")
	}
	if !c.started {
		t.Fatal("启动成功后组件应处于已启动状态")
	}
	if c.Publisher == nil {
		t.Fatal("发布侧启用时 Publisher 应装配完成")
	}

	// 后台流水线把事件投递到 Kafka 桩并回写 SENT_SUCCESS，作为"确实在运行"的可观察效果
	ctx := context.Background()
	if err := c.Publisher.Publish(ctx, Event{EventID: "evt-start-ok", Topic: "topic", Payload: "payload"}); err != nil {
		t.Fatalf("发布事件失败: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		var stored model.SysEventOutbox
		if err := gormDB.First(&stored, "event_id = ?", "evt-start-ok").Error; err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		if stored.Status == model.OutboxStatusSentSuccess {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("后台流水线未投递事件，status=%s", stored.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pub.calls == 0 {
		t.Fatal("Kafka 发布者应收到推送调用")
	}

	if err := c.Close(); err != nil {
		t.Fatalf("关闭事件组件失败: %v", err)
	}
}

// TestComponentsStartAndClose 验证后台任务可正常启动并关闭
func TestComponentsStartAfterCanceledContext(t *testing.T) {
	db, done := dbtest.New(t, dbtest.WithTables(modelSysEventTables()...))
	defer done()
	c, err := NewComponents(Deps{
		DB: db, TxExecutor: tx.NewLocalRunner(db), KafkaPublisher: &stubPublisher{},
		DistLockFactory: newTestLockFactory(t), IDGenerator: snowflaketest.NewTestGenerator(),
		DbType: enums.MySQL, AppName: "startup-retry",
	}, Config{OutboxEnabled: true, FetchFrequencyMS: 50})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Start(canceled); !errors.Is(err, context.Canceled) || c.started || c.processor != nil {
		t.Fatalf("错误的启动状态: started=%v err=%v", c.started, err)
	}
	live, stop := context.WithCancel(context.Background())
	defer stop()
	if err := c.Start(live); err != nil {
		t.Fatal(err)
	}
	first := c.processor
	stop()
	ctx, cancelWait := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelWait()
	if err := c.Start(ctx); err != nil || c.processor == first {
		t.Fatalf("父上下文结束后应重建处理器: %v", err)
	}
	if err := c.Publisher.Publish(ctx, Event{EventID: "after-retry", Topic: "orders"}); err != nil {
		t.Fatal(err)
	}
	for {
		var row model.SysEventOutbox
		if err := db.WithContext(ctx).First(&row, "event_id = ?", "after-retry").Error; err != nil {
			t.Fatal(err)
		}
		if row.Status == model.OutboxStatusSentSuccess {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(context.Background()); err == nil {
		t.Fatal("关闭后不能假装启动成功")
	}
}

func TestComponentsStartAndClose(t *testing.T) {
	gormDB, cleanup := dbtest.New(t, dbtest.WithTables(modelSysEventTables()...))
	defer cleanup()

	c, err := NewComponents(
		Deps{
			DB:              gormDB,
			TxExecutor:      passthroughExecutor{},
			KafkaPublisher:  &stubPublisher{},
			DistLockFactory: newTestLockFactory(t),
			IDGenerator:     snowflaketest.NewTestGenerator(),
			DbType:          enums.MySQL,
			AppName:         "app",
		},
		Config{OutboxEnabled: true},
	)
	if err != nil {
		t.Fatalf("装配事件组件失败: %v", err)
	}
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("启动后台任务失败: %v", err)
	}
	// 重复启动应幂等返回
	if err := c.Start(context.Background()); err != nil {
		t.Fatalf("重复启动应返回 nil，实际 %v", err)
	}
	// 给轮询 goroutine 一点时间跑一轮空任务
	time.Sleep(200 * time.Millisecond)
	if err := c.Close(); err != nil {
		t.Fatalf("关闭事件组件失败: %v", err)
	}
}

// TestMustNewAndStartPanicsOnFailure 验证初始化失败时 Fail Fast
func TestMustNewAndStartPanicsOnFailure(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("初始化失败应 panic")
		}
	}()
	// 发布侧与消费侧均未启用，NewComponents 失败 → panic
	MustNewAndStart(Deps{}, Config{})
}

// modelSysEventTables 返回事件组件所需的全部数据表模型
func modelSysEventTables() []schema.Tabler {
	return []schema.Tabler{
		model.SysEventOutbox{},
		model.SysEventOutboxDlq{},
		model.SysEventInbox{},
		model.SysEventInboxDlq{},
	}
}

type edgePublisher struct{}

func (edgePublisher) Publish(context.Context, yomikafka.PublishRequest) error { return nil }
func (edgePublisher) PublishBatch(context.Context, []yomikafka.PublishRequest) error {
	return nil
}

func (edgePublisher) PublishJSON(context.Context, string, string, any) error {
	return errors.New("publish")
}
func (edgePublisher) PublishAsync(context.Context, yomikafka.PublishRequest) error { return nil }
func (edgePublisher) PublishBatchAsync(context.Context, []yomikafka.PublishRequest) error {
	return nil
}
func (edgePublisher) PublishJSONAsync(context.Context, string, string, any) error { return nil }
func (edgePublisher) Close() error                                                { return nil }

func TestComponents_StartGuards(t *testing.T) {
	skipped := &Components{lockFactory: stubDistLockFactory{}, cfg: cfg.Runtime{InboxEnabled: true}}
	if err := skipped.Start(context.TODO()); err == nil {
		t.Fatal("缺少收件箱死信处理器应失败")
	}

	outboxComp := &Components{lockFactory: stubDistLockFactory{}, cfg: cfg.Runtime{OutboxEnabled: true}}
	if err := outboxComp.Start(context.Background()); err == nil {
		t.Fatal("缺少发件箱依赖应失败")
	}
	preset := &Components{
		lockFactory: stubDistLockFactory{},
		processor:   &outbox.Processor{},
		cfg:         cfg.Runtime{OutboxEnabled: true, FetchFrequency: time.Millisecond},
	}
	if err := preset.Start(context.Background()); err == nil {
		t.Fatal("过短的抓取频率应拒绝启动")
	}
	replay := &Components{
		lockFactory: stubDistLockFactory{},
		cfg:         cfg.Runtime{InboxEnabled: true},
		inboxDlqHandler: &InboxDlqHandler{
			dlqRepo:        &repo.InboxDlqRepo{},
			inboxRepo:      &repo.InboxRepo{},
			kafkaPublisher: &stubPublisher{},
			cfg:            cfg.Runtime{InboxDlqFrequency: time.Millisecond},
		},
	}
	if err := replay.Start(context.TODO()); err == nil {
		t.Fatal("过短的收件箱死信频率应拒绝启动")
	}
}

func TestComponents_StartPartialFailures(t *testing.T) {
	ctx := context.Background()
	comp := &Components{
		cfg: cfg.Runtime{
			ServiceName:    "svc",
			OutboxEnabled:  true,
			FetchFrequency: time.Second,
		},
		lockFactory: stubDistLockFactory{},
		processor:   &outbox.Processor{},
		dlqHandler:  outbox.NewDlqHandler(cfg.Runtime{ServiceName: "svc"}, nil, nil, nil, nil, nil),
	}
	if err := comp.Start(ctx); err == nil {
		t.Fatal("死信轮询频率非法时应启动失败")
	}

	retain := &Components{
		lockFactory: stubDistLockFactory{},
		retentionCleaner: NewRetentionCleaner(cfg.Runtime{
			ServiceName:   "svc",
			OutboxCleanup: cfg.CleanupRuntime{Enabled: true},
		}, nil, nil),
	}
	if err := retain.Start(ctx); err == nil {
		t.Fatal("清理仓储缺失时应启动失败")
	}
}
