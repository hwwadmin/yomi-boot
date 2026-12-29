// Package event 组装消息队列事件组件
//
// @author zwei
package event

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/outbox"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	yomiredis "github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/component/common/roundrobin"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"

	"gorm.io/gorm"
)

// Deps 事件组件依赖
type Deps struct {
	DB              *gorm.DB
	TxExecutor      tx.Executor
	Transport       wire.Transport // 调度投递和死信重投需要同步确认
	DistLockFactory distlock.DistLockFactory
	Redis           yomiredis.RedisService
	IDGenerator     snowflake.Generator
	DbType          enums.DbType
	AppName         string
}

// Components 消息队列事件组件
type Components struct {
	Publisher      *Publisher
	Receiver       *Receiver
	NormalReceiver *NormalReceiver
	*Scheduler
}

// Scheduler 只管理后台投递、重投和清理，不拥有调用方的数据库或消息代理。
type Scheduler struct {
	cfg cfg.Runtime

	outboxRepo       *repo.OutboxRepo
	dlqHandler       *outbox.DlqHandler
	inboxDlqHandler  *InboxDlqHandler
	skipInboxReplay  bool
	retentionCleaner *RetentionCleaner
	processor        *outbox.Processor
	transport        wire.Transport
	txExecutor       tx.Executor
	lockFactory      distlock.DistLockFactory

	mu      sync.Mutex
	runCtx  context.Context
	cancel  context.CancelFunc
	wait    func() error
	started bool
	closed  bool
}

var _ io.Closer = (*Components)(nil)

// NewComponents 创建消息队列事件组件（按 publisher/consumer 开关装配）
func NewComponents(deps Deps, eventCfg Config) (*Components, error) {
	scheduler, err := NewScheduler(deps, eventCfg)
	if err != nil {
		return nil, err
	}
	c := &Components{Scheduler: scheduler}
	if eventCfg.OutboxEnabled {
		c.Publisher = NewPublisher(c.outboxRepo, c.cfg, deps.IDGenerator, deps.DbType)
	}
	if eventCfg.InboxEnabled {
		c.Receiver, err = newInboxReceiver(deps, c.cfg)
		if err != nil {
			return nil, err
		}
		c.NormalReceiver = NewNormalReceiver()
	}
	return c, nil
}

// NewOutboxPublisher 只写发件箱，不创建投递任务或连接消息代理。
func NewOutboxPublisher(deps Deps, eventCfg Config) (*Publisher, error) {
	if !eventCfg.OutboxEnabled {
		return nil, errors.New("event: 发布侧未启用")
	}
	runtime, err := deps.runtime(eventCfg)
	if err != nil {
		return nil, err
	}
	return NewPublisher(repo.NewOutboxRepo(deps.DB), runtime, deps.IDGenerator, deps.DbType), nil
}

// NewInboxReceiver 只装配收件与幂等处理，重投由调度器单独负责。
func NewInboxReceiver(deps Deps, eventCfg Config) (*Receiver, error) {
	if !eventCfg.InboxEnabled {
		return nil, errors.New("event: 消费侧未启用")
	}
	runtime, err := deps.runtime(eventCfg)
	if err != nil {
		return nil, err
	}
	return newInboxReceiver(deps, runtime)
}

func newInboxReceiver(deps Deps, runtime cfg.Runtime) (*Receiver, error) {
	if deps.DistLockFactory == nil {
		return nil, errors.New("event: 分布式锁工厂未初始化")
	}
	if deps.Redis == nil {
		return nil, errors.New("event: Redis 服务未初始化")
	}
	return NewReceiver(repo.NewInboxRepo(deps.DB), repo.NewInboxDlqRepo(deps.DB), deps.TxExecutor, deps.DistLockFactory, deps.Redis, runtime, deps.IDGenerator), nil
}

func (deps Deps) runtime(eventCfg Config) (cfg.Runtime, error) {
	if !eventCfg.AnyEnabled() {
		return cfg.Runtime{}, errors.New("event: 发布侧与消费侧均未启用")
	}
	if deps.DB == nil {
		return cfg.Runtime{}, errors.New("event: 数据库未初始化")
	}
	if tx.IsTransaction(deps.DB) {
		return cfg.Runtime{}, ErrTransactionMismatch
	}
	if deps.TxExecutor == nil {
		return cfg.Runtime{}, errors.New("event: 事务执行器未初始化")
	}
	if local, ok := deps.TxExecutor.(*tx.LocalRunner); ok && !local.UsesRoot(deps.DB) {
		return cfg.Runtime{}, ErrTransactionMismatch
	}
	if deps.IDGenerator == nil {
		return cfg.Runtime{}, errors.New("event: ID 生成器未初始化")
	}
	if err := eventCfg.InboxReplay.Validate(); err != nil {
		return cfg.Runtime{}, err
	}
	runtime := runtimeFrom(eventCfg, deps.AppName)
	if err := validateServiceNameLen(runtime.ServiceName); err != nil {
		return cfg.Runtime{}, errors.Wrap(err, "event")
	}

	return runtime, nil
}

// NewScheduler 只构建调度所需的仓储和处理器，不创建业务发布者或接收者。
func NewScheduler(deps Deps, eventCfg Config) (*Scheduler, error) {
	runtime, err := deps.runtime(eventCfg)
	if err != nil {
		return nil, err
	}
	if eventCfg.InboxEnabled && eventCfg.InboxReplay == ReplayRequired && deps.Transport == nil {
		return nil, errors.New("event: 收件箱死信重投需要支持确认的发布者")
	}
	if deps.Transport != nil && (eventCfg.OutboxEnabled || eventCfg.InboxReplay != ReplayOff) {
		if err := wire.RequireAck(deps.Transport); err != nil {
			return nil, err
		}
	}

	c := &Scheduler{
		cfg:         runtime,
		txExecutor:  deps.TxExecutor,
		lockFactory: deps.DistLockFactory,
	}
	outboxRepo := repo.NewOutboxRepo(deps.DB)
	inboxRepo := repo.NewInboxRepo(deps.DB)

	if runtime.OutboxEnabled {
		if deps.Transport == nil {
			return nil, errors.New("event: 事件传输未初始化")
		}
		dlqRepo := repo.NewOutboxDlqRepo(deps.DB)
		c.outboxRepo = outboxRepo
		c.dlqHandler = outbox.NewDlqHandler(
			runtime, outboxRepo, dlqRepo, deps.Transport, deps.TxExecutor, deps.IDGenerator,
		)
		c.transport = deps.Transport
	}

	if runtime.InboxEnabled {
		inboxDlqRepo := repo.NewInboxDlqRepo(deps.DB)
		c.skipInboxReplay = eventCfg.InboxReplay == ReplayOff || deps.Transport == nil
		if !c.skipInboxReplay {
			c.inboxDlqHandler = NewInboxDlqHandler(runtime, inboxDlqRepo, inboxRepo, deps.Transport)
		}

	}

	if runtime.OutboxCleanup.Enabled || runtime.InboxCleanup.Enabled {
		c.retentionCleaner = NewRetentionCleaner(runtime, outboxRepo, inboxRepo)
	}

	return c, nil
}

// NewAndStart 创建并启动事件组件；任一步失败时在返回前释放已创建资源
func NewAndStart(deps Deps, eventCfg Config) (c *Components, err error) {
	comp, err := NewComponents(deps, eventCfg)
	if err != nil {
		return nil, err
	}
	// 延迟清理须用局部变量承接组件：失败路径 return nil, err 会把命名返回值 c 置空，
	// 若 defer 直接调 c.Close() 将对 nil 组件解引用 panic
	defer func() {
		if err != nil {
			err = errors.Join(err, comp.Close())
		}
	}()
	err = comp.Start(context.Background())
	if err != nil {
		return nil, err
	}
	return comp, nil
}

// Start 启动事件后台任务（发件箱抓取/发送/超时回收/DLQ，收件箱死信重投，过期数据清理）。
// 任一后台任务启动失败时取消已启动任务。父上下文结束后可重新 Start，显式 Close 后不可复用。
func (c *Scheduler) Start(parentCtx context.Context) error {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("event: 组件已关闭")
	}
	if err := parentCtx.Err(); err != nil {
		return err
	}
	if c.started {
		if c.wait == nil {
			return errors.New("event: 调度任务已经由宿主管理")
		}
		if c.runCtx.Err() == nil {
			return nil
		}
		if err := c.stopLocked(); err != nil {
			return err
		}
	}
	// 与托管模式共用同一套校验和轮询。所有任务登记成功后才放行。
	var loops localLoops
	if err := c.prepareLocked(parentCtx, roundrobin.Managed(&loops)); err != nil {
		return err
	}
	c.wait = loops.start(c.runCtx, c.cancel)
	return nil
}

// Prepare 登记受应用管理的任务。调用方须在所有轮询退出后关闭组件。
func (c *Scheduler) Prepare(active context.Context, schedule roundrobin.Schedule) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if schedule == nil {
		return errors.New("event: 未提供调度器")
	}
	return c.prepareLocked(active, schedule)
}

// ErrNoTasks 表示未启用投递、重投或清理任务。
var ErrNoTasks = errors.New("event: 未启用可执行的投递、重投或清理任务")

func (c *Scheduler) prepareLocked(parent context.Context, schedule roundrobin.Schedule) error {
	if c.started || c.closed {
		return errors.New("event: 已启动或已关闭")
	}
	if err := parent.Err(); err != nil {
		return err
	}
	if c.lockFactory == nil {
		return errors.New("event: 分布式锁工厂未初始化")
	}
	if !c.cfg.OutboxEnabled && !c.replaysInbox() && c.retentionCleaner == nil {
		return ErrNoTasks
	}
	c.runCtx, c.cancel = context.WithCancel(parent)
	if err := c.scheduleTasks(c.runCtx, schedule); err != nil {
		return errors.Join(err, c.stopLocked())
	}
	if err := c.runCtx.Err(); err != nil {
		return errors.Join(err, c.stopLocked())
	}
	c.started = true
	return nil
}

// Drain 在停止轮询和完成在途抓取后等待发送与状态回写。
func (c *Scheduler) Drain(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.processor != nil {
		return c.processor.Drain(ctx)
	}
	return nil
}

func (c *Scheduler) replaysInbox() bool {
	return c.cfg.InboxEnabled && !c.skipInboxReplay
}

func (c *Scheduler) scheduleTasks(runCtx context.Context, schedule roundrobin.Schedule) error {
	if c.cfg.OutboxEnabled {
		if c.processor == nil {
			processor, err := outbox.NewProcessor(
				c.cfg, c.outboxRepo, c.dlqHandler, c.transport, c.txExecutor, runCtx,
			)
			if err != nil {
				return err
			}
			c.processor = processor
		}

		fetcher := outbox.NewFetcher(c.cfg, c.outboxRepo, c.processor)
		if err := fetcher.Schedule(schedule, c.lockFactory); err != nil {
			return err
		}

		fetchTimeout := outbox.NewFetchTimeout(c.cfg, c.outboxRepo)
		if err := fetchTimeout.Schedule(schedule, c.lockFactory); err != nil {
			return err
		}

		if err := c.dlqHandler.Schedule(schedule, c.lockFactory); err != nil {
			return err
		}
	} else {
		logger.Info(runCtx, "[消息队列事件]发布侧未启用，跳过发件箱后台任务")
	}

	if c.replaysInbox() {
		if c.inboxDlqHandler == nil {
			return errors.New("event: 收件箱死信处理器未初始化")
		}
		if err := c.inboxDlqHandler.Schedule(schedule, c.lockFactory); err != nil {
			return err
		}
	}

	if c.retentionCleaner != nil {
		if err := c.retentionCleaner.Schedule(schedule, c.lockFactory); err != nil {
			return err
		}
	}

	return nil
}

// ResetDlqRetryCountInTimeRange 将指定创建时间范围内的 DLQ 重试计数清零，供人工恢复
func (c *Scheduler) ResetDlqRetryCountInTimeRange(ctx context.Context, from, to time.Time) (int64, error) {
	if c.dlqHandler == nil {
		return 0, errors.New("event: 发布侧未启用，无 DLQ 能力")
	}
	return c.dlqHandler.ResetRetryCountInTimeRange(ctx, from, to)
}

// Close 等待独立启动的轮询退出后再关闭发送池。托管模式由宿主先等待轮询退出。
func (c *Scheduler) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return c.stopLocked()
}

func (c *Scheduler) stopLocked() error {
	var err error
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	if c.wait != nil {
		err = c.wait()
		c.wait = nil
	}
	if c.processor != nil {
		err = errors.Join(err, c.processor.Close())
		c.processor = nil
	}
	c.runCtx = nil
	c.started = false
	return err
}
