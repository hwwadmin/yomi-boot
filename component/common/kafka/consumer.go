package kafka

import (
	"context"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/task"
	"github.com/hwwadmin/yomi-boot/internal/telemetry"

	kafkago "github.com/segmentio/kafka-go"
)

// 消费者重试退避常量
const (
	consumerRetryInitialDelay = 500 * time.Millisecond // consumerRetryInitialDelay 是消费重试初始等待时长
	consumerRetryMaxDelay     = 10 * time.Second       // consumerRetryMaxDelay 是消费重试最大等待时长
	consumerRetryJitterMin    = 8                      // consumerRetryJitterMin 是退避抖动下限比例分子（分母 10，即 80%）
	consumerRetryJitterMax    = 12                     // consumerRetryJitterMax 是退避抖动上限比例分子（分母 10，即 120%）
	consumerRetryJitterDenom  = 10                     // consumerRetryJitterDenom 是退避抖动比例分母
)

// consumerRuntime 表示消费者管理器的连接与默认拉取参数
type consumerRuntime struct {
	brokers     []string        // brokers 是 Kafka broker 地址列表
	minBytes    int             // minBytes 是单次拉取最小字节数默认值
	maxBytes    int             // maxBytes 是单次拉取最大字节数默认值
	maxWait     time.Duration   // maxWait 是拉取等待时长默认值
	startOffset int64           // startOffset 是消费起始偏移量默认值
	dialer      *kafkago.Dialer // dialer 是带 SASL/TLS 能力的连接拨号器
}

// kafkaReader 是消费者使用的拉取、提交与关闭能力
type kafkaReader interface {
	FetchMessage(ctx context.Context) (kafkago.Message, error)
	CommitMessages(ctx context.Context, msgs ...kafkago.Message) error
	Close() error
}

// consumer 封装单个 Kafka 消费者实例
type consumer struct {
	work *task.Work

	reader            kafkaReader // reader 是底层 Kafka 消费者
	maxHandlerRetries int         // maxHandlerRetries 是 handler 返回 Retry 时的最大重试次数，-1 表示无限
	closeMu           sync.Mutex  // closeMu 保护 closed 并发调用
	closed            bool        // closed 标记是否已关闭
}

// consumeLogObserver 非空时在丢弃或提交失败日志写出前被调用，供测试确认日志与提交的先后
var consumeLogObserver func(kind string)

// consumerManager 管理多个消费者实例的启动、停止与释放
type consumerManager struct {
	runtimeCfg consumerRuntime           // runtimeCfg 是 Kafka 消费者运行时配置
	mu         sync.Mutex                // mu 保护 entries 并发访问
	entries    map[string]*consumerEntry // entries 是按标识管理的消费者实例
	closed     bool                      // 和 entries 共用 mu，关闭后不再接受 Start
}

type Subscriptions interface {
	Subscribe(context.Context, task.Gate, string, ConsumerConfig, ConsumeHandler) error
}

type Manager interface {
	ConsumerService
	Subscriptions
	CloseContext(context.Context) error
}

// Subscribe 在启动阶段校验参数，应用就绪后才创建 reader。任务返回即已关闭 reader。
func (m *consumerManager) Subscribe(ctx context.Context, g task.Gate, id string, cfg ConsumerConfig, handler ConsumeHandler) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if handler == nil || id == "" {
		return errors.New("kafka: 缺少订阅标识或处理器")
	}
	entry, err := m.reserve(g.Intake(), id, cfg)
	if err != nil {
		return err
	}
	err = g.Serve(id, func(w task.Work) (result error) {
		defer func() { result = errors.Join(result, m.finish(id, entry)) }()
		if err := task.WaitReady(entry.ctx, g.Ready()); err != nil {
			return err
		}
		instance := entry.open()
		instance.work = &w
		return instance.run(entry.ctx, handler)
	})
	if err != nil {
		return errors.Join(err, m.finish(id, entry))
	}
	return nil
}

// ConsumerService 表示 Kafka 消费者管理能力接口
type ConsumerService interface {
	// Start 启动消费者，handler 通过 ConsumeResult 返回处理结果
	Start(parentCtx context.Context, id string, cfg ConsumerConfig, handler ConsumeHandler) error
	// Stop 停止并移除指定消费者
	Stop(id string) error
	// StopAll 停止当前全部消费者，之后仍可 Start
	StopAll() error
	// Close 停止全部消费者并永久关闭管理器
	Close() error
}

var _ ConsumerService = (*consumerManager)(nil)

// consumerEntry 表示一个受管消费者的运行态
type consumerEntry struct {
	readerCfg kafkago.ReaderConfig
	retries   int
	consumer  *consumer          // consumer 是消费者实例
	cancel    context.CancelFunc // cancel 用于停止消费循环
	done      chan struct{}      // done 在消费者退出后关闭
	ctx       context.Context    // ctx 是消费者独立运行上下文
}

// NewConsumerManager 根据消费者管理器配置创建消费者管理器；ctx 约束连接验证，消费者在 Start 时才建立连接
func NewConsumerManager(ctx context.Context, cfg ConsumerManagerConfig) (Manager, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	conn, err := newConnection(cfg.Connection)
	if err != nil {
		return nil, err
	}
	if err := validateConnection(ctx, conn, cfg.Connection.DialTimeout()); err != nil {
		return nil, errors.Wrap(err, "kafka连接验证失败")
	}

	logger.Info(ctx,
		"初始化 Kafka 消费者管理器成功",
		"brokers", strings.Join(conn.brokers, ","),
		"security_protocol", NormalizeSecurityProtocol(cfg.Connection.SecurityProtocol),
		"sasl_mechanism", NormalizeSASLMechanism(cfg.Connection.SASLMechanism),
		"min_bytes", cfg.MinBytes,
		"max_bytes", cfg.MaxBytes,
		"max_wait_seconds", cfg.MaxWaitSeconds,
		"start_offset", cfg.StartOffset,
	)

	return &consumerManager{
		runtimeCfg: newConsumerRuntime(cfg, conn),
		entries:    make(map[string]*consumerEntry),
	}, nil
}

// newConsumerRuntime 将消费者管理器配置转换为运行时默认参数
func newConsumerRuntime(cfg ConsumerManagerConfig, conn connection) consumerRuntime {
	startOffset := kafkago.FirstOffset
	if strings.TrimSpace(cfg.StartOffset) == "latest" {
		startOffset = kafkago.LastOffset
	}
	return consumerRuntime{
		brokers:     conn.brokers,
		minBytes:    cfg.MinBytes,
		maxBytes:    cfg.MaxBytes,
		maxWait:     cfg.MaxWait(),
		startOffset: startOffset,
		dialer:      conn.dialer,
	}
}

// Start 启动消费者，handler 通过 ConsumeResult 返回处理结果
func (m *consumerManager) Start(
	parentCtx context.Context,
	id string,
	cfg ConsumerConfig,
	handler ConsumeHandler,
) error {
	if handler == nil {
		return errors.New("消费处理函数不能为空")
	}

	entry, err := m.reserve(parentCtx, id, cfg)
	if err != nil {
		return err
	}
	instance := entry.open()
	go func() {
		defer func() {
			if err := m.finish(id, entry); err != nil {
				logger.Error(entry.ctx, "关闭 Kafka 消费者失败", "consumer_id", id, "error", err)
			}
		}()
		defer func() {
			if r := recover(); r != nil {
				logger.Error(entry.ctx, "Kafka 消费者 goroutine panic", "consumer_id", id, "panic", r)
			}
		}()
		if err := instance.run(entry.ctx, handler); err != nil && entry.ctx.Err() == nil {
			logger.Error(entry.ctx, "Kafka 消费者异常退出", "consumer_id", id, "error", err)
		}
	}()

	return nil
}

// Stop 停止并移除指定消费者；若消费者已停止或不存在则幂等返回 nil
func (m *consumerManager) Stop(id string) error {
	m.mu.Lock()
	entry, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	// 由 finish 在协程退出时释放 ID，停止期间不可启动第二个同名消费者。
	m.mu.Unlock()

	entry.cancel()
	<-entry.done
	return nil
}

// StopAll 停止并移除全部消费者
func (m *consumerManager) StopAll() error {
	return m.stopAll(context.Background(), false)
}

// Close 停止全部消费者并释放管理器
func (m *consumerManager) Close() error {
	return m.CloseContext(context.Background())
}

// CloseContext 先通知所有消费者停止，再按调用方的剩余时间等待，避免慢 handler 阻塞其他消费者的取消。
func (m *consumerManager) CloseContext(ctx context.Context) error {
	return m.stopAll(ctx, true)
}

func (m *consumerManager) stopAll(ctx context.Context, permanent bool) error {
	m.mu.Lock()
	if permanent {
		m.closed = true
	}
	// 前一次关闭可能只完成了取消通知，后续 Close 仍须等待尚未退出的实例。
	entries := make([]*consumerEntry, 0, len(m.entries))
	for _, entry := range m.entries {
		entries = append(entries, entry)
	}
	m.mu.Unlock()
	for _, entry := range entries {
		entry.cancel()
	}
	ctx = appctx.OrBackground(ctx)
	for _, entry := range entries {
		select {
		case <-entry.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// reserve 在 Start 同步预留全局标识，不创建 reader 或启动消费。
func (m *consumerManager) reserve(
	parentCtx context.Context,
	id string,
	cfg ConsumerConfig,
) (*consumerEntry, error) {
	if id == "" {
		return nil, errors.New("kafka 消费者标识不能为空")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return nil, errors.Sentinel(ErrConsumerManagerClosed)
	}
	if _, exists := m.entries[id]; exists {
		return nil, errors.Newf("kafka 消费者已存在: %s", id)
	}

	readerCfg, err := buildReaderConfig(m.runtimeCfg, cfg)
	if err != nil {
		return nil, err
	}
	if err = readerCfg.Validate(); err != nil {
		return nil, err
	}
	retries, err := effectiveMaxHandlerRetries(cfg)
	if err != nil {
		return nil, err
	}

	ctx, cancel := appctx.WithCancel(parentCtx)
	entry := &consumerEntry{
		readerCfg: readerCfg,
		retries:   retries,
		cancel:    cancel,
		done:      make(chan struct{}),
		ctx:       ctx,
	}
	m.entries[id] = entry

	return entry, nil
}

// finish 在消费者协程退出时清理登记信息并关闭资源
func (m *consumerManager) finish(id string, entry *consumerEntry) error {
	// 连接释放期间仍保留登记，确保 Close 能等待它，且同名订阅不会提前启动。
	entry.cancel()
	var err error
	if entry.consumer != nil {
		err = entry.consumer.close()
	}
	m.mu.Lock()
	if current, ok := m.entries[id]; ok && current == entry {
		delete(m.entries, id)
	}
	close(entry.done)
	m.mu.Unlock()
	return err
}

func (e *consumerEntry) open() *consumer {
	e.consumer = &consumer{reader: kafkago.NewReader(e.readerCfg), maxHandlerRetries: e.retries}
	return e.consumer
}

// run 阻塞消费消息。重试时在同一条消息上退避，成功或丢弃时提交偏移量
func (c *consumer) run(ctx context.Context, handler ConsumeHandler) error {
	if handler == nil {
		return errors.New("消费处理函数不能为空")
	}

	for {
		kafkaMsg, err := c.fetchMessageWithRetry(ctx)
		if err != nil {
			return err
		}

		if err := c.processFetched(ctx, handler, kafkaMsg); err != nil {
			return err
		}
	}
}

func (c *consumer) processFetched(ctx context.Context, handler ConsumeHandler, msg kafkago.Message) error {
	if c.work != nil {
		done, ok := c.work.AwaitAdmission()
		if !ok {
			return context.Canceled
		}
		defer done()
		ctx = c.work.Active
	}
	return c.processMessageWithRetry(ctx, handler, fromKafkaMessage(msg), msg)
}

// processMessageWithRetry 处理单条消息。重试时在同一条消息上退避，成功或丢弃时提交偏移量
func (c *consumer) processMessageWithRetry(
	ctx context.Context,
	handler ConsumeHandler,
	msg Message,
	kafkaMsg kafkago.Message,
) error {
	retryCtx := ctx
	if c.work != nil {
		retryCtx = c.work.Intake
	}
	retries := 0
	delay := jitterDelay(consumerRetryInitialDelay)
	for {
		// 保留原始消息用于重试，避免处理器原地改写切片污染后续投递。
		attempt := msg
		attempt.Key = cloneBytes(msg.Key)
		attempt.Value = cloneBytes(msg.Value)
		attempt.Headers = cloneHeaders(msg.Headers)
		result := invokeConsumeHandler(ctx, handler, attempt)
		if result != ConsumeOK && result != ConsumeRetry && result != ConsumeRetryManaged && result != ConsumeDrop {
			logger.Warn(ctx, "Kafka 消费结果未知，已按可重试处理", "status", result.String())
			result = ConsumeRetry
		}
		if result == ConsumeOK || result == ConsumeDrop {
			if err := c.commitMessageWithRetry(ctx, kafkaMsg); err != nil {
				logConsumeCommitFailed(ctx, msg, err)
				return err
			}
			if result == ConsumeDrop {
				logConsumeDrop(ctx, msg, result)
			}
			return nil
		}

		if err := retryCtx.Err(); err != nil {
			return err
		}
		// 暂停期间保留当前消息，不消耗重试额度或按上限提交。成功确认不受影响。
		if c.work != nil {
			if err := c.work.WaitForIntake(); err != nil {
				return err
			}
		}
		if result != ConsumeRetryManaged && c.maxHandlerRetries >= 0 && retries >= c.maxHandlerRetries {
			if err := c.commitMessageWithRetry(ctx, kafkaMsg); err != nil {
				logConsumeCommitFailed(ctx, msg, err)
				return err
			}
			logConsumeDropExceeded(ctx, msg, retries, c.maxHandlerRetries)
			return nil
		}

		if m := telemetry.From(ctx); m != nil {
			m.KafkaRetries.Add(1)
		}
		logConsumeRetry(ctx, msg, result)
		if result != ConsumeRetryManaged {
			retries++
		}
		if err := waitForRetry(retryCtx, delay); err != nil {
			return err
		}
		if err := retryCtx.Err(); err != nil {
			return err
		}
		// 退避期间也可能发生降级，重试调用前再次检查。
		if c.work != nil {
			if err := c.work.WaitForIntake(); err != nil {
				return err
			}
		}
		delay = nextRetryDelay(delay)
	}
}

// close 释放消费者连接，幂等安全
func (c *consumer) close() error {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if err := c.reader.Close(); err != nil {
		return errors.Wrap(err, "关闭 Kafka 消费者失败")
	}
	return nil
}

// invokeConsumeHandler 调用消费 handler 并捕获 panic，按可重试失败处理
func invokeConsumeHandler(ctx context.Context, handler ConsumeHandler, msg Message) (result ConsumeResult) {
	defer func() {
		if r := recover(); r != nil {
			result = Retry()
			logger.Error(ctx, "Kafka 消费 handler panic",
				"panic", r,
				"topic", msg.Topic,
				"partition", msg.Partition,
				"offset", msg.Offset,
			)
		}
	}()
	return handler(ctx, msg)
}

// fetchMessageWithRetry 拉取消息，瞬时故障时按指数退避重试直至成功或上下文结束
func (c *consumer) fetchMessageWithRetry(ctx context.Context) (kafkago.Message, error) {
	var msg kafkago.Message
	err := retryWithBackoff(ctx, "拉取 Kafka 消息失败，准备重试", func() error {
		if c.work != nil {
			if err := c.work.WaitForIntake(); err != nil {
				return err
			}
		}
		fetched, err := c.reader.FetchMessage(ctx)
		if err != nil {
			return err
		}
		msg = fetched
		return nil
	})
	return msg, err
}

// commitMessageWithRetry 提交偏移量，瞬时故障时按指数退避重试直至成功或上下文结束
func (c *consumer) commitMessageWithRetry(ctx context.Context, msg kafkago.Message) error {
	return retryWithBackoff(ctx, "提交 Kafka 偏移量失败，准备重试", func() error {
		return c.reader.CommitMessages(ctx, msg)
	})
}

// retryWithBackoff 在瞬时故障时按指数退避重试，上下文取消或超时时立即返回
func retryWithBackoff(ctx context.Context, warnMsg string, operation func() error) error {
	delay := jitterDelay(consumerRetryInitialDelay)
	for {
		err := operation()
		if err == nil {
			return nil
		}
		// Reader 的单次请求可能使用独立的超时上下文，仅消费上下文结束时才退出。
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}

		logger.Warn(ctx, warnMsg, "error", err, "retry_after", delay)
		if err := waitForRetry(ctx, delay); err != nil {
			return err
		}
		delay = nextRetryDelay(delay)
	}
}

// waitForRetry 等待重试间隔，上下文结束时返回错误
func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// nextRetryDelay 计算下一次重试等待时长，采用指数退避、设上限并施加抖动
func nextRetryDelay(current time.Duration) time.Duration {
	next := current * 2
	if next > consumerRetryMaxDelay {
		next = consumerRetryMaxDelay
	}
	return jitterDelay(next)
}

// jitterDelay 将等待时长抖动到 [delay*80%, delay*120%] 区间，避免多消费者同时重试惊群
func jitterDelay(delay time.Duration) time.Duration {
	if delay <= 0 {
		return delay
	}

	min := delay * consumerRetryJitterMin / consumerRetryJitterDenom
	max := delay * consumerRetryJitterMax / consumerRetryJitterDenom
	if max <= min {
		return delay
	}
	return min + time.Duration(rand.Int64N(int64(max-min)+1))
}

// logConsumeRetry 记录消费处理需重试的日志，偏移量未提交时将在同一会话内重试同一条消息
func logConsumeRetry(ctx context.Context, msg Message, result ConsumeResult) {
	logger.Warn(ctx,
		"Kafka 消费处理需重试，偏移量未提交",
		"status", result.String(),
		"topic", msg.Topic,
		"partition", msg.Partition,
		"offset", msg.Offset,
	)
}

// logConsumeDrop 记录消息丢弃日志。只在偏移量提交成功后调用
func logConsumeDrop(ctx context.Context, msg Message, result ConsumeResult) {
	notifyConsumeLog("drop")
	logger.Warn(ctx,
		"Kafka 消息已丢弃，偏移量已提交",
		"status", result.String(),
		"topic", msg.Topic,
		"partition", msg.Partition,
		"offset", msg.Offset,
	)
}

// logConsumeDropExceeded 记录 handler 重试超限后自动丢弃的告警日志。只在偏移量提交成功后调用
func logConsumeDropExceeded(ctx context.Context, msg Message, retries int, maxRetries int) {
	notifyConsumeLog("drop-exceeded")
	logger.Error(ctx,
		"Kafka 消息重试次数已超限，已自动丢弃",
		"topic", msg.Topic,
		"partition", msg.Partition,
		"offset", msg.Offset,
		"retries", retries,
		"max_handler_retries", maxRetries,
	)
}

// logConsumeCommitFailed 记录偏移量提交失败。此时消息尚未跳过，还会被再次投递
func logConsumeCommitFailed(ctx context.Context, msg Message, err error) {
	notifyConsumeLog("commit-failed")
	logger.Error(ctx,
		"Kafka 偏移量提交失败，消息未跳过",
		"error", err,
		"topic", msg.Topic,
		"partition", msg.Partition,
		"offset", msg.Offset,
	)
}

// notifyConsumeLog 通知测试观察者。生产路径上观察者为空
func notifyConsumeLog(kind string) {
	if consumeLogObserver != nil {
		consumeLogObserver(kind)
	}
}

// fromKafkaMessage 将 kafka-go 消息转换为业务消息结构
func fromKafkaMessage(msg kafkago.Message) Message {
	headers := make([]Header, 0, len(msg.Headers))
	for _, header := range msg.Headers {
		headers = append(headers, Header{
			Key:   header.Key,
			Value: header.Value,
		})
	}

	return Message{
		Topic:     msg.Topic,
		Partition: msg.Partition,
		Offset:    msg.Offset,
		Key:       msg.Key,
		Value:     msg.Value,
		Time:      msg.Time,
		Headers:   headers,
	}
}

// buildReaderConfig 根据运行时配置与消费参数构建 Reader 配置
func buildReaderConfig(runtimeCfg consumerRuntime, cfg ConsumerConfig) (kafkago.ReaderConfig, error) {
	if err := validateConsumerConfig(cfg); err != nil {
		return kafkago.ReaderConfig{}, err
	}

	readerCfg := kafkago.ReaderConfig{
		Brokers:     runtimeCfg.brokers,
		GroupID:     cfg.GroupID,
		GroupTopics: slices.Clone(cfg.Topics),
		MinBytes:    firstPositive(cfg.MinBytes, runtimeCfg.minBytes, 1),
		MaxBytes:    firstPositive(cfg.MaxBytes, runtimeCfg.maxBytes, 10e6),
		MaxWait:     firstDuration(cfg.MaxWait, runtimeCfg.maxWait, time.Second),
		StartOffset: firstOffset(cfg.StartOffset, runtimeCfg.startOffset),
		Dialer:      runtimeCfg.dialer,
	}

	// kafka-go NewReader 对最小拉取字节数大于最大值的组合直接 panic，须在校验层拦截
	if readerCfg.MinBytes > readerCfg.MaxBytes {
		return kafkago.ReaderConfig{}, errors.Newf("min_bytes(%d) 不能大于 max_bytes(%d)",
			readerCfg.MinBytes, readerCfg.MaxBytes)
	}

	return readerCfg, nil
}

// validateConsumerConfig 校验消费者订阅参数
func validateConsumerConfig(cfg ConsumerConfig) error {
	if len(cfg.Topics) == 0 {
		return errors.New("kafka 消费主题不能为空")
	}
	if strings.TrimSpace(cfg.GroupID) == "" {
		return errors.New("kafka 消费组不能为空")
	}
	if _, err := effectiveMaxHandlerRetries(cfg); err != nil {
		return err
	}
	// kafka-go 消费组只接受最早/最新。其他数字会在 NewReader 里 panic，须在校验层拦截
	if cfg.StartOffset != 0 &&
		cfg.StartOffset != kafkago.FirstOffset &&
		cfg.StartOffset != kafkago.LastOffset {
		return errors.Newf("kafka 消费起始偏移仅支持 0、最早(%d) 或最新(%d)",
			kafkago.FirstOffset, kafkago.LastOffset)
	}
	return nil
}

// effectiveMaxHandlerRetries 返回生效的 handler 最大重试次数，未设置时默认 -1（无限重试）
func effectiveMaxHandlerRetries(cfg ConsumerConfig) (int, error) {
	retries := -1
	if cfg.MaxHandlerRetries != nil {
		retries = *cfg.MaxHandlerRetries
	}
	if retries < -1 {
		return 0, errors.New("kafka 消费 handler 最大重试次数不能小于 -1")
	}
	return retries, nil
}

// firstPositive 返回第一个大于 0 的整数值，均无效时返回 0
func firstPositive(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

// firstDuration 返回第一个大于 0 的时长值，均无效时返回 0
func firstDuration(values ...time.Duration) time.Duration {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

// firstOffset 返回第一个非 0 的偏移量，均无效时返回 kafka.FirstOffset
func firstOffset(values ...int64) int64 {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return kafkago.FirstOffset
}
