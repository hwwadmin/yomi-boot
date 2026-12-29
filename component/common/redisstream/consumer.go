// Package redisstream 提供 Redis Stream 消费组能力
//
// @author zwei
package redisstream

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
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

	redisv9 "github.com/redis/go-redis/v9"
)

// 消费重试退避常量
const (
	consumerRetryInitialDelay = 500 * time.Millisecond
	consumerRetryMaxDelay     = 10 * time.Second
	consumerRetryJitterMin    = 8
	consumerRetryJitterMax    = 12
	consumerRetryJitterDenom  = 10
	ackRetryMaxAttempts       = 5 // ackRetryMaxAttempts 是 XACK 最大尝试次数（含首次），超限留 PEL
	ackRetryInitialDelay      = 100 * time.Millisecond
	ackRetryMaxDelay          = 1 * time.Second // ack 退避上限，避免读循环被长时间拖住
)

// deadMeta 是写入死信独立 meta 字段的 JSON 结构
type deadMeta struct {
	OriginalID string `json:"original_id"`      // OriginalID 是原 stream 中的 entry id
	Stream     string `json:"stream"`           // Stream 是逻辑 stream 名
	Packed     bool   `json:"packed,omitempty"` // 扩展字段使用 DeadFieldsField 存放
}

// ConsumerService 表示 Redis Stream 消费者管理能力
type ConsumerService interface {
	// Start 同步确保消费组可用后启动消费循环；建组失败或管理器已 Close 时返回 error，同一 id 不可重复注册
	Start(parentCtx context.Context, id string, cfg GroupConfig, handler Handler) error
	// Stop 停止并移除指定消费者；等待退出受 stop_timeout 限制，超时后登记 orphan 并返回（同 id 不可再 Start 直至协程退出）
	Stop(id string) error
	// StopAll 同时通知全部消费者，等待共用一次 stop_timeout，超时返回未退出的 ID
	StopAll() error
	// Close 禁止新启动并执行 StopAll。超时后可再次调用以等待剩余消费者退出
	Close() error
}

// ConsumerManager 管理多个消费组订阅
type ConsumerManager struct {
	client      *redisv9.Client           // client 是底层 Redis 客户端
	runtime     RuntimeConfig             // runtime 是运行时默认参数
	stopTimeout time.Duration             // stopTimeout 是 Stop 等待协程退出的超时
	mu          sync.Mutex                // mu 保护 entries、orphans 与 closed
	entries     map[string]*consumerEntry // entries 是按标识管理的活跃消费者
	orphans     map[string]*consumerEntry // orphans 登记停止中、尚未退出的消费者
	closed      bool                      // closed 标记 Close 之后禁止再 Start
}

var _ ConsumerService = (*ConsumerManager)(nil)

// consumerEntry 表示一个受管消费者的运行态
type consumerEntry struct {
	cancel context.CancelFunc // cancel 用于停止消费循环
	done   chan struct{}      // done 在消费者退出后关闭
	ctx    context.Context    // ctx 是消费者独立运行上下文
}

// NewConsumerManager 创建消费者管理器
func NewConsumerManager(client *redisv9.Client, runtime RuntimeConfig) *ConsumerManager {
	if client == nil {
		panic("redisstream: NewConsumerManager client 不能为 nil")
	}
	stopTimeout := runtime.StopTimeout
	if stopTimeout <= 0 {
		stopTimeout = time.Duration(defaultStopTimeoutMS) * time.Millisecond
	}
	return &ConsumerManager{
		client:      client,
		runtime:     runtime,
		stopTimeout: stopTimeout,
		entries:     make(map[string]*consumerEntry),
		orphans:     make(map[string]*consumerEntry),
	}
}

// Start 启动消费者；同步创建消费组，失败时返回 error 且不启动消费循环
func (m *ConsumerManager) Start(
	parentCtx context.Context,
	id string,
	cfg GroupConfig,
	handler Handler,
) error {
	if handler == nil {
		return errors.New("redisstream: 消费处理函数不能为空")
	}
	if strings.TrimSpace(id) == "" {
		return errors.New("redisstream: 消费者标识不能为空")
	}
	resolved, err := m.resolveGroupConfig(cfg)
	if err != nil {
		return err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("redisstream: ConsumerManager 已关闭")
	}
	if _, exists := m.entries[id]; exists {
		m.mu.Unlock()
		return errors.Newf("redisstream: 消费者已存在: %s", id)
	}
	if _, exists := m.orphans[id]; exists {
		m.mu.Unlock()
		return errors.Newf("redisstream: 消费者仍在停止中: %s", id)
	}
	m.mu.Unlock()

	c := &consumer{
		client:  m.client,
		runtime: m.runtime,
		cfg:     resolved,
	}
	if err := c.ensureGroup(parentCtx, resolved.start); err != nil {
		return err
	}

	entry, err := m.register(parentCtx, id)
	if err != nil {
		return err
	}

	go func() {
		defer m.finish(id, entry)
		defer func() {
			if r := recover(); r != nil {
				logger.Error(entry.ctx, "Redis Stream 消费者 goroutine panic", "consumer_id", id, "panic", r)
			}
		}()
		if err := c.run(entry.ctx, handler); err != nil {
			logger.Warn(entry.ctx, "Redis Stream 消费者退出", "consumer_id", id, "error", err)
		}
	}()

	return nil
}

// Stop 停止指定消费者；在锁内转入停止中状态，等待超时后返回，避免 handler 不响应取消时永久挂起。
// 停止期间同 id 不可再 Start，直至旧协程退出（finish 清理 orphan）。
func (m *ConsumerManager) Stop(id string) error {
	m.mu.Lock()
	entry, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	delete(m.entries, id)
	m.orphans[id] = entry
	m.mu.Unlock()

	entry.cancel()
	timer := time.NewTimer(m.stopTimeout)
	defer timer.Stop()
	select {
	case <-entry.done:
		return nil
	case <-timer.C:
		logger.Error(entry.ctx, "Redis Stream 消费者停止超时，协程仍存活；同 id 禁止再 Start 直至退出",
			"consumer_id", id,
			"timeout", m.stopTimeout,
		)
		return nil
	}
}

// StopAll 停止本轮调用时已登记的全部消费者。
func (m *ConsumerManager) StopAll() error {
	return m.stopAll(false)
}

// Close 禁止新消费者启动，并等待所有已登记的消费者退出。
func (m *ConsumerManager) Close() error {
	return m.stopAll(true)
}

func (m *ConsumerManager) stopAll(permanent bool) error {
	m.mu.Lock()
	if permanent {
		m.closed = true
	}
	// 以实例为单位取快照，包含并发 Stop 或上轮超时留下的协程。
	for id, entry := range m.entries {
		m.orphans[id] = entry
		delete(m.entries, id)
	}
	waiting := maps.Clone(m.orphans)
	m.mu.Unlock()

	timer := time.NewTimer(m.stopTimeout)
	defer timer.Stop()
	for _, entry := range waiting {
		entry.cancel()
	}
	for _, entry := range waiting {
		select {
		case <-entry.done:
		case <-timer.C:
			var pending []string
			for id, e := range waiting {
				select {
				case <-e.done:
				default:
					pending = append(pending, id)
				}
			}
			if len(pending) == 0 {
				return nil
			}
			slices.Sort(pending)
			return errors.Wrap(context.DeadlineExceeded, "redisstream: 停止超时，尚未退出的消费者: %v", pending)
		}
	}
	return nil
}

// finish 在消费者协程退出时清理 entries/orphans 登记并关闭 done
func (m *ConsumerManager) finish(id string, entry *consumerEntry) {
	defer close(entry.done)
	m.mu.Lock()
	if current, ok := m.entries[id]; ok && current == entry {
		delete(m.entries, id)
	}
	if current, ok := m.orphans[id]; ok && current == entry {
		delete(m.orphans, id)
	}
	m.mu.Unlock()
}

// resolveGroupConfig 校验并解析消费组参数，补齐全局默认值
func (m *ConsumerManager) resolveGroupConfig(cfg GroupConfig) (resolvedGroupConfig, error) {
	stream := strings.TrimSpace(cfg.Stream)
	group := strings.TrimSpace(cfg.Group)
	consumerName := strings.TrimSpace(cfg.Consumer)
	if stream == "" {
		return resolvedGroupConfig{}, errors.New("redisstream: stream 不能为空")
	}
	if group == "" {
		return resolvedGroupConfig{}, errors.New("redisstream: group 不能为空")
	}
	if consumerName == "" {
		return resolvedGroupConfig{}, errors.New("redisstream: consumer 不能为空")
	}

	start := strings.TrimSpace(cfg.Start)
	if start == "" {
		start = "$"
	}

	count := cfg.Count
	if count <= 0 {
		count = m.runtime.Count
	}
	block := cfg.Block
	if block <= 0 {
		block = m.runtime.Block
	}
	claimMinIdle := cfg.ClaimMinIdle
	if claimMinIdle <= 0 {
		claimMinIdle = m.runtime.ClaimMinIdle
	}
	claimInterval := cfg.ClaimInterval
	if claimInterval <= 0 {
		claimInterval = m.runtime.ClaimInterval
	}

	deadStream := strings.TrimSpace(cfg.DeadStream)
	if deadStream == "" {
		deadStream = stream + "_dead"
	}
	if deadStream == stream {
		return resolvedGroupConfig{}, errors.New("redisstream: 死信流不能与原流相同")
	}

	return resolvedGroupConfig{
		logicalStream: stream,
		streamKey:     m.runtime.KeyPrefix + stream,
		group:         group,
		consumer:      consumerName,
		start:         start,
		count:         count,
		block:         block,
		claimMinIdle:  claimMinIdle,
		claimInterval: claimInterval,
		deadStreamKey: m.runtime.KeyPrefix + deadStream,
	}, nil
}

// resolvedGroupConfig 是已解析的消费组运行参数
type resolvedGroupConfig struct {
	logicalStream string        // logicalStream 是逻辑 stream 名
	streamKey     string        // streamKey 是带前缀的 Redis key
	group         string        // group 是消费组名
	consumer      string        // consumer 是本实例消费者名
	start         string        // start 是建组起始 id
	count         int64         // count 是单次拉取条数
	block         time.Duration // block 是 XREADGROUP 阻塞时长
	claimMinIdle  time.Duration // claimMinIdle 是 PEL 认领最小空闲
	claimInterval time.Duration // claimInterval 是 PEL 回收周期
	deadStreamKey string        // deadStreamKey 是死信 stream 的 Redis key
}

// consumer 表示单个消费组订阅的运行实例
type consumer struct {
	work *task.Work

	client  *redisv9.Client     // client 是底层 Redis 客户端
	runtime RuntimeConfig       // runtime 是运行时默认参数
	cfg     resolvedGroupConfig // cfg 是已解析的订阅参数
}

// intakeContext 约束完整的网络往返。Redis 的 BLOCK 只限制服务端等待消息的时间。
func (c *consumer) intakeContext(parent context.Context) (context.Context, context.CancelFunc) {
	if c.work == nil || c.work.MaxIntakeBlock <= 0 {
		return parent, func() {}
	}
	return context.WithTimeout(parent, 2*c.work.MaxIntakeBlock)
}

// readWindow 给定离下一次认领的间隔，返回 Redis BLOCK 和空读后等待时长。
// 对于极短预算，避免依赖 Redis 的定时唤醒精度。负值表示不发送 BLOCK，0 表示永久阻塞。
func (c *consumer) readWindow(remaining time.Duration) (block, pause time.Duration) {
	block = remaining
	if c.cfg.block > 0 {
		block = min(block, c.cfg.block)
	}
	if c.work != nil && c.work.MaxIntakeBlock > 0 {
		limit := c.work.MaxIntakeBlock
		if limit < 100*time.Millisecond {
			return -1, min(max(time.Millisecond, block), 25*time.Millisecond)
		}
		block = min(block, limit)
	}
	return max(time.Millisecond, block), 0
}

// run 在同一循环中轮流读取新消息和认领待处理消息。必须先结束整批处理和确认，
// 再启动下一轮 XAUTOCLAIM，避免认领自己仍在处理或尚未批量确认的消息。
func (c *consumer) run(ctx context.Context, handler Handler) error {
	interval := c.cfg.claimInterval
	if interval <= 0 {
		interval = defaultClaimIntervalMS * time.Millisecond
	}
	var nextClaim time.Time

	delay := jitterDelay(consumerRetryInitialDelay)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		if !time.Now().Before(nextClaim) {
			c.claimPending(ctx, handler)
			if err := ctx.Err(); err != nil {
				return err
			}
			nextClaim = time.Now().Add(interval)
		}
		if c.work != nil {
			if err := c.work.WaitForIntake(); err != nil {
				return err
			}
		}
		block, pause := c.readWindow(time.Until(nextClaim))
		readCtx, cancel := c.intakeContext(ctx)
		streams, err := c.client.XReadGroup(readCtx, &redisv9.XReadGroupArgs{
			Group:    c.cfg.group,
			Consumer: c.cfg.consumer,
			Streams:  []string{c.cfg.streamKey, ">"},
			Count:    c.cfg.count,
			Block:    block,
		}).Result()
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if c.work == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				return err
			}
			if errors.Is(err, redisv9.Nil) {
				if pause > 0 {
					if err := waitForRetry(ctx, pause); err != nil {
						return err
					}
				}
				// 阻塞超时无消息说明 Redis 仍可用，重置退避
				delay = jitterDelay(consumerRetryInitialDelay)
				continue
			}
			if redisv9.HasErrorPrefix(err, "NOGROUP") {
				// 运行中丢失进度时使用最早保留记录，不能用首次建组的 $ 跳过故障期间的写入。
				setup, cancel := c.intakeContext(ctx)
				err = c.ensureGroup(setup, "0")
				cancel()
				if err == nil {
					logger.Warn(ctx, "Redis Stream 消费组丢失，已恢复，可能重放保留消息", "stream", c.cfg.logicalStream, "group", c.cfg.group)
					delay = jitterDelay(consumerRetryInitialDelay)
					continue
				}
			}
			logger.Warn(ctx, "Redis Stream XREADGROUP 失败，准备重试",
				"error", err,
				"retry_after", delay,
			)
			if waitErr := waitForRetry(ctx, delay); waitErr != nil {
				return waitErr
			}
			delay = nextRetryDelay(delay)
			continue
		}

		delay = jitterDelay(consumerRetryInitialDelay)
		for _, stream := range streams {
			if err := c.processMessages(ctx, handler, stream.Messages); err != nil {
				return err
			}
		}
	}
}

// ensureGroup 仅建组，遇到其他实例已创建的组时不能重置其进度。
func (c *consumer) ensureGroup(ctx context.Context, start string) error {
	err := c.client.XGroupCreateMkStream(ctx, c.cfg.streamKey, c.cfg.group, start).Err()
	if err == nil || isBusyGroup(err) {
		return nil
	}
	return errors.Wrap(err, "创建消费组失败 stream=%s group=%s", c.cfg.logicalStream, c.cfg.group)
}

// claimPending 回收空闲超过阈值的 PEL 消息。一轮认领异常不能中断新消息消费。
func (c *consumer) claimPending(ctx context.Context, handler Handler) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error(ctx, "Redis Stream claim 执行 panic",
				"stream", c.cfg.logicalStream, "group", c.cfg.group, "panic", r)
		}
	}()
	start := "0-0"
	for {
		if ctx.Err() != nil {
			return
		}
		if c.work != nil && c.work.WaitForIntake() != nil {
			return
		}
		claimCtx, cancel := c.intakeContext(ctx)
		messages, next, err := c.client.XAutoClaim(claimCtx, &redisv9.XAutoClaimArgs{
			Stream:   c.cfg.streamKey,
			Group:    c.cfg.group,
			Consumer: c.cfg.consumer,
			MinIdle:  c.cfg.claimMinIdle,
			Start:    start,
			Count:    c.cfg.count,
		}).Result()
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !errors.Is(err, redisv9.Nil) && !errors.Is(err, context.Canceled) {
				logger.Warn(ctx, "Redis Stream XAUTOCLAIM 失败",
					"stream", c.cfg.logicalStream,
					"group", c.cfg.group,
					"error", err,
				)
			}
			return
		}
		if err := c.processMessages(ctx, handler, messages); err != nil {
			return
		}
		// 空列表只表示这一页没有认领到消息。Redis 7 扫满 COUNT*10 条尚未空闲的 PEL 时
		// 会返回空列表和非 0-0 游标，必须沿游标继续，否则后面已经空闲的消息本轮会被漏掉。
		// 游标为空或没有前进时停止，避免服务器反复给出同一位置时空转。
		if next == "" || next == "0-0" || next == start {
			return
		}
		start = next
	}
}

func (c *consumer) pauseCount() uint64 {
	if c.work == nil || c.work.PauseCount == nil {
		return 0
	}
	return c.work.PauseCount()
}

// 正常批次只查询一次投递代次。暂停时先确认已处理的前缀，恢复后重新验证剩余消息。
func (c *consumer) processMessages(intake context.Context, handler Handler, messages []redisv9.XMessage) error {
	active := intake
	if c.work != nil {
		active = c.work.Active
	}
	var original []int64
	for len(messages) > 0 {
		pauses := c.pauseCount()
		lookup, cancel := c.intakeContext(intake)
		attempts, err := c.deliveryAttempts(lookup, messages)
		cancel()
		if err != nil {
			logger.Warn(active, "读取 Redis Stream 投递次数失败，保留在 PEL", "stream", c.cfg.logicalStream, "error", err)
			return active.Err()
		}
		if original == nil {
			original = attempts
		} else {
			for i, attempt := range attempts {
				if attempt != original[i] {
					attempts[i] = 0
				}
			}
		}
		n, err := c.consumeSegment(intake, active, handler, messages, attempts, pauses)
		if err != nil || n == len(messages) || c.work == nil || c.work.AwaitResume == nil || intake.Err() != nil {
			return err
		}
		if err := c.work.WaitForIntake(); err != nil {
			return err
		}
		messages, original = messages[n:], original[n:]
	}
	return nil
}

// consumeSegment 返回已检查的前缀长度。确认结束后才释放准入计数，等待恢复时不占用在途数。
func (c *consumer) consumeSegment(intake, ctx context.Context, handler Handler, messages []redisv9.XMessage, attempts []int64, pauses uint64) (int, error) {
	ackIDs := make([]delivery, 0, len(messages))
	for i, msg := range messages {
		if attempts[i] == 0 {
			continue
		}
		entry := Entry{
			Stream: c.cfg.logicalStream,
			ID:     msg.ID,
			Values: stringifyValues(msg.Values),
		}
		// 已收到 Stop 时不能启动新的业务调用。
		if intake.Err() != nil || ctx.Err() != nil {
			return i, c.flushAcks(ctx, ackIDs)
		}
		if c.work != nil {
			done, ok := c.work.Admit()
			if !ok {
				return i, c.flushAcks(ctx, ackIDs)
			}
			// 批次最终确认或死信写入后才释放计数。
			defer done()
			// 前一条处理器运行期间可能已完整经历一次暂停与恢复。
			if c.pauseCount() != pauses {
				return i, c.flushAcks(ctx, ackIDs)
			}
		}
		if attempts[i] > 1 {
			if m := telemetry.From(ctx); m != nil {
				m.StreamRetries.Add(1)
			}
		}
		result := invokeHandler(ctx, handler, entry)
		if result == HandleDead {
			// Handler 可以原地修改 Values。仅在转死信时从原始消息重建字段。
			entry.Values = stringifyValues(msg.Values)
		}

		shouldAck, err := c.finalizeHandleResult(ctx, entry, result, attempts[i])
		if err != nil {
			return i, err
		}
		if shouldAck {
			ackIDs = append(ackIDs, delivery{id: entry.ID, attempt: attempts[i]})
		}
	}
	return len(messages), c.flushAcks(ctx, ackIDs)
}

func (c *consumer) flushAcks(ctx context.Context, ackIDs []delivery) error {
	if len(ackIDs) == 0 {
		return ctx.Err()
	}
	// 只确认已经处理完成的条目。停止时为最后一批 XACK 提供独立的有界收尾时间。
	if ctx.Err() == nil {
		if err := c.ackWithRetry(ctx, ackIDs...); err == nil || ctx.Err() == nil {
			return err
		}
	}
	grace := time.Second
	if c.runtime.StopTimeout > 0 && c.runtime.StopTimeout < grace {
		grace = c.runtime.StopTimeout
	}
	ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	if err := c.ackWithRetry(ackCtx, ackIDs...); err != nil {
		return err
	}
	return ctx.Err()
}

// finalizeHandleResult 按 Handler 返回值收尾，返回是否应纳入本批确认
func (c *consumer) finalizeHandleResult(ctx context.Context, entry Entry, result HandleResult, attempt int64) (bool, error) {
	switch result {
	case HandleAck:
		return true, nil
	case HandleDead:
		if err := c.moveToDead(ctx, entry, attempt); err != nil {
			logger.Error(ctx, "写入 Redis Stream dead 失败，保留在 PEL",
				"stream", entry.Stream,
				"id", entry.ID,
				"error", err,
			)
		}
		return false, nil
	case HandleRetry:
		logger.Warn(ctx, "Redis Stream 消费返回 Retry，保留在 PEL 并继续",
			"stream", entry.Stream,
			"id", entry.ID,
		)
		return false, nil
	default:
		logger.Warn(ctx, "Redis Stream 未知 HandleResult，按 Retry 保留在 PEL 并继续",
			"stream", entry.Stream,
			"id", entry.ID,
			"result", result,
		)
		return false, nil
	}
}

// ackWithRetry 批量提交 XACK；瞬时失败有限次退避重试，超限或不可恢复错误则放弃并留 PEL
func (c *consumer) ackWithRetry(ctx context.Context, ids ...delivery) error {
	if len(ids) == 0 {
		return nil
	}
	args := []any{c.cfg.group, c.cfg.consumer}
	for _, d := range ids {
		args = append(args, d.id, d.attempt)
	}
	delay := jitterDelay(ackRetryInitialDelay)
	for attempt := 1; attempt <= ackRetryMaxAttempts; attempt++ {
		err := ackDeliveries.Run(ctx, c.client, []string{c.cfg.streamKey}, args...).Err()
		if err == nil {
			return nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if isUnrecoverableStreamError(err) {
			logger.Error(ctx, "Redis Stream XACK 不可恢复失败，保留在 PEL",
				"ids", ids,
				"error", err,
			)
			return nil
		}
		if attempt >= ackRetryMaxAttempts {
			logger.Error(ctx, "Redis Stream XACK 重试超限，保留在 PEL",
				"ids", ids,
				"attempts", attempt,
				"error", err,
			)
			return nil
		}
		logger.Warn(ctx, "Redis Stream XACK 失败，准备重试",
			"ids", ids,
			"attempt", attempt,
			"error", err,
		)
		if waitErr := waitForRetry(ctx, delay); waitErr != nil {
			return waitErr
		}
		delay = nextAckRetryDelay(delay)
	}
	return nil
}

// isUnrecoverableStreamError 判断是否为不宜继续重试的 Stream 错误
func isUnrecoverableStreamError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, redisv9.ErrClosed) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "NOGROUP") || strings.Contains(msg, "WRONGTYPE")
}

// nextAckRetryDelay 计算 XACK 专用退避（上限低于读循环重试）
func nextAckRetryDelay(current time.Duration) time.Duration {
	next := current * 2
	if next > ackRetryMaxDelay {
		next = ackRetryMaxDelay
	}
	return jitterDelay(next)
}

// moveToDead 原子地转存并确认当前投递。XADD 失败时不会执行 XACK。
func (c *consumer) moveToDead(ctx context.Context, entry Entry, attempt int64) error {
	// Lua unpack 的返回值受栈容量限制。将一次 XADD 的字段数限制在安全范围内，
	// 保持转存与 XACK 在同一脚本内，历史消息和外部发布的消息也能转存。
	const maxInlineDeadFields = 3000
	packed := len(entry.Values) > maxInlineDeadFields
	metaRaw, err := json.Marshal(deadMeta{
		OriginalID: entry.ID,
		Stream:     entry.Stream,
		Packed:     packed,
	})
	if err != nil {
		return errors.Wrap(err, "序列化死信 meta 失败")
	}
	args := []any{c.cfg.group, c.cfg.consumer, entry.ID, attempt}
	if c.runtime.DefaultMaxLen > 0 {
		args = append(args, "MAXLEN", "~", c.runtime.DefaultMaxLen)
	}
	args = append(args, "*", DeadMetaField, string(metaRaw))
	var pairs [][2][]byte
	for key, value := range entry.Values {
		if key == DeadMetaField {
			if _, exists := entry.Values[DeadOriginField]; exists {
				continue
			}
			key = DeadOriginField
		}
		if packed && key != PayloadField && key != DeadOriginField {
			// 键和值都可能含非 UTF-8 字节，不能按 JSON 字符串编码。
			pairs = append(pairs, [2][]byte{[]byte(key), []byte(value)})
			continue
		}
		args = append(args, key, value)
	}
	if packed {
		data, err := json.Marshal(pairs)
		if err != nil {
			return errors.Wrap(err, "序列化死信字段失败")
		}
		args = append(args, DeadFieldsField, data)
	}
	keys := []string{c.cfg.streamKey, c.cfg.deadStreamKey}
	if err := deadLetter.Run(ctx, c.client, keys, args...).Err(); err != nil {
		return errors.Wrap(err, "Redis Stream dead XADD 失败")
	}
	return nil
}

// invokeHandler 调用消费 handler 并捕获 panic，按 HandleRetry 处理
func invokeHandler(ctx context.Context, handler Handler, entry Entry) (result HandleResult) {
	defer func() {
		if r := recover(); r != nil {
			result = HandleRetry
			logger.Error(ctx, "Redis Stream 消费 handler panic",
				"panic", r,
				"stream", entry.Stream,
				"id", entry.ID,
			)
		}
	}()
	return handler(ctx, entry)
}

// stringifyValues 将 Redis 返回的字段值统一转为 string map
func stringifyValues(values map[string]any) map[string]string {
	out := make(map[string]string, len(values))
	for k, v := range values {
		out[k] = valueToString(v)
	}
	if data, ok := out[DeadFieldsField]; ok {
		var meta deadMeta
		var pairs [][2][]byte
		if json.Unmarshal([]byte(out[DeadMetaField]), &meta) == nil && meta.Packed && json.Unmarshal([]byte(data), &pairs) == nil {
			delete(out, DeadFieldsField)
			for _, pair := range pairs {
				out[string(pair[0])] = string(pair[1])
			}
		}
	}
	return out
}

// valueToString 将单个字段值转为字符串
func valueToString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(t)
	}
}

// isBusyGroup 判断错误是否表示消费组已存在
func isBusyGroup(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "BUSYGROUP")
}

// waitForRetry 等待退避时长，上下文取消时立即返回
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

// jitterDelay 为基准退避时长加上抖动
func jitterDelay(base time.Duration) time.Duration {
	n := consumerRetryJitterMin + rand.IntN(consumerRetryJitterMax-consumerRetryJitterMin+1)
	return base * time.Duration(n) / time.Duration(consumerRetryJitterDenom)
}

// nextRetryDelay 计算下一次指数退避时长并加抖动
func nextRetryDelay(current time.Duration) time.Duration {
	next := current * 2
	if next > consumerRetryMaxDelay {
		next = consumerRetryMaxDelay
	}
	return jitterDelay(next)
}

func (m *ConsumerManager) register(parentCtx context.Context, id string) (*consumerEntry, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("redisstream: ConsumerManager 已关闭")
	}
	if _, exists := m.entries[id]; exists {
		m.mu.Unlock()
		return nil, errors.Newf("redisstream: 消费者已存在: %s", id)
	}
	if _, exists := m.orphans[id]; exists {
		m.mu.Unlock()
		return nil, errors.Newf("redisstream: 消费者仍在停止中: %s", id)
	}
	ctx, cancel := appctx.WithCancel(parentCtx)
	entry := &consumerEntry{cancel: cancel, done: make(chan struct{}), ctx: ctx}
	m.entries[id] = entry
	m.mu.Unlock()
	return entry, nil
}

type Subscriptions interface {
	Subscribe(context.Context, task.Gate, string, GroupConfig, Handler) error
}

// Subscribe 先预留 ID，再准备消费组，应用就绪后才读取消息。退出凭据包括最后一批确认。
func (m *ConsumerManager) Subscribe(ctx context.Context, g task.Gate, id string, cfg GroupConfig, handler Handler) error {
	// 直接使用借入的客户端，保证所有读写都经过原命令钩子。WithTimeout 丢失钩子。
	if !m.client.Options().ContextTimeoutEnabled {
		return errors.New("redisstream: 托管订阅要求 Redis 客户端设置 ContextTimeoutEnabled=true")
	}
	if handler == nil || strings.TrimSpace(id) == "" {
		return errors.New("redisstream: 缺少订阅标识或处理器")
	}
	resolved, err := m.resolveGroupConfig(cfg)
	if err != nil {
		return err
	}

	entry, err := m.register(g.Intake(), id)
	if err != nil {
		return err
	}
	release := func() {
		entry.cancel()
		m.finish(id, entry)
	}
	c := &consumer{client: m.client, runtime: m.runtime, cfg: resolved}
	if err = c.ensureGroup(ctx, resolved.start); err != nil {
		release()
		return err
	}
	err = g.Serve(id, func(w task.Work) error {
		defer release()
		if err := task.WaitReady(entry.ctx, g.Ready()); err != nil {
			return err
		}
		c.work = &w
		return c.run(entry.ctx, handler)
	})
	if err != nil {
		release()
	}
	return err
}
