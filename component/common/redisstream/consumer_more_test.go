// Redis Stream 消费辅助函数、ack 重试与发布边界的补充测试
//
// @author zwei
package redisstream

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"

	redisv9 "github.com/redis/go-redis/v9"
)

// TestValueToString 验证字段值的三种转换分支
func TestValueToString(t *testing.T) {
	if got := valueToString("s"); got != "s" {
		t.Fatalf("string 分支不符: %q", got)
	}
	if got := valueToString([]byte("bytes")); got != "bytes" {
		t.Fatalf("[]byte 分支不符: %q", got)
	}
	if got := valueToString(42); got != "42" {
		t.Fatalf("default 分支不符: %q", got)
	}
	if got := stringifyValues(map[string]any{"a": "1", "b": []byte("2"), "c": 3})["c"]; got != "3" {
		t.Fatalf("stringifyValues 转换不符: %q", got)
	}
}

// TestIsUnrecoverableStreamError 验证 XACK 不可恢复错误判定
func TestIsUnrecoverableStreamError(t *testing.T) {
	if isUnrecoverableStreamError(nil) {
		t.Fatal("nil 错误不应判定为不可恢复")
	}
	if !isUnrecoverableStreamError(redisv9.ErrClosed) {
		t.Fatal("ErrClosed 应判定为不可恢复")
	}
	for _, msg := range []string{"NOGROUP no such group", "WRONGTYPE operation"} {
		if !isUnrecoverableStreamError(errors.New(msg)) {
			t.Fatalf("错误 %q 应判定为不可恢复", msg)
		}
	}
	if isUnrecoverableStreamError(errors.New("connection refused")) {
		t.Fatal("瞬时错误不应判定为不可恢复")
	}
}

// TestIsBusyGroup 验证消费组已存在错误判定
func TestIsBusyGroup(t *testing.T) {
	if isBusyGroup(nil) {
		t.Fatal("nil 错误不应判定为 BUSYGROUP")
	}
	if !isBusyGroup(errors.New("BUSYGROUP Consumer Group name already exists")) {
		t.Fatal("BUSYGROUP 应判定命中")
	}
	if isBusyGroup(errors.New("other error")) {
		t.Fatal("其他错误不应命中")
	}
}

// TestAckAndRetryDelays 验证 XACK 与读循环退避的抖动区间
// 抖动在封顶之后施加，名义上限允许 ±20% 溢出（与 event 包退避设计一致）
func TestAckAndRetryDelays(t *testing.T) {
	for i := 0; i < 50; i++ {
		ackLow := ackRetryMaxDelay * consumerRetryJitterMin / consumerRetryJitterDenom
		ackHigh := ackRetryMaxDelay * consumerRetryJitterMax / consumerRetryJitterDenom
		if got := nextAckRetryDelay(ackRetryMaxDelay); got < ackLow || got > ackHigh {
			t.Fatalf("ack 退避 %s 超出 [%s, %s]", got, ackLow, ackHigh)
		}
		low := consumerRetryMaxDelay * consumerRetryJitterMin / consumerRetryJitterDenom
		high := consumerRetryMaxDelay * consumerRetryJitterMax / consumerRetryJitterDenom
		if got := nextRetryDelay(consumerRetryMaxDelay); got < low || got > high {
			t.Fatalf("读循环退避 %s 超出 [%s, %s]", got, low, high)
		}
	}
}

// TestWaitForRetry 验证正常等待与上下文取消
func TestWaitForRetry(t *testing.T) {
	if err := waitForRetry(context.Background(), 10*time.Millisecond); err != nil {
		t.Fatalf("正常等待不应报错: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitForRetry(ctx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消上下文应立即返回 Canceled，实际 %v", err)
	}
}

// TestEntryPayload 验证载荷提取的空值与命中分支
func TestEntryPayload(t *testing.T) {
	var nilEntry Entry
	if nilEntry.Payload() != nil {
		t.Fatal("nil Values 应返回 nil")
	}
	if got := (Entry{Values: map[string]string{"other": "x"}}).Payload(); got != nil {
		t.Fatalf("缺省字段应返回 nil，实际 %v", got)
	}
	if string((Entry{Values: map[string]string{PayloadField: "abc"}}).Payload()) != "abc" {
		t.Fatal("命中字段应返回内容")
	}
}

// TestInvokeHandler 验证 handler 正常返回与 panic 恢复
func TestInvokeHandler(t *testing.T) {
	entry := Entry{Stream: "s", ID: "1-1"}
	if got := invokeHandler(context.Background(), func(context.Context, Entry) HandleResult {
		return HandleAck
	}, entry); got != HandleAck {
		t.Fatalf("正常返回不符: %v", got)
	}
	if got := invokeHandler(context.Background(), func(context.Context, Entry) HandleResult {
		panic("handler boom")
	}, entry); got != HandleRetry {
		t.Fatalf("panic 应按 HandleRetry 处理: %v", got)
	}
}

// streamLen 返回 stream 的当前消息数
func streamLen(t *testing.T, client *redisv9.Client, key string) int64 {
	t.Helper()
	n, err := client.XLen(context.Background(), key).Result()
	if err != nil {
		t.Fatalf("XLen %s 失败: %v", key, err)
	}
	return n
}

// unreachableRedis 返回连向无人监听端口的客户端，用来制造可重试的网络错误。
// 关闭共享容器或关闭客户端都会影响其他用例，或被当成不可恢复错误。
func unreachableRedis() *redisv9.Client {
	return redisv9.NewClient(&redisv9.Options{
		Addr:                  "127.0.0.1:1",
		MaxRetries:            -1,
		DialTimeout:           50 * time.Millisecond,
		ReadTimeout:           50 * time.Millisecond,
		WriteTimeout:          50 * time.Millisecond,
		ContextTimeoutEnabled: true,
	})
}

// newTestConsumer 构建指向临时 Redis 的 consumer 实例
func newTestConsumer(t *testing.T) (*consumer, *redisv9.Client, func()) {
	t.Helper()
	client, cleanup := redistest.NewClient(t)
	return &consumer{
		client: client,
		cfg: resolvedGroupConfig{
			logicalStream: "s",
			streamKey:     "s",
			group:         "g",
			consumer:      "c1",
			deadStreamKey: "s_dead",
		},
	}, client, cleanup
}

// autoClaimPage 是测试替身返回的一页 XAUTOCLAIM 结果
type autoClaimPage struct {
	messages []redisv9.XMessage
	next     string
}

// scriptedAutoClaim 按预设页序返回 XAUTOCLAIM，不访问真实 Redis。
// 用手写页序覆盖空页加后续游标，不依赖服务器对 XAUTOCLAIM 的具体返回。
type scriptedAutoClaim struct {
	mu    sync.Mutex
	pages []autoClaimPage
	calls []string
}

func (s *scriptedAutoClaim) DialHook(next redisv9.DialHook) redisv9.DialHook { return next }

func (s *scriptedAutoClaim) ProcessPipelineHook(next redisv9.ProcessPipelineHook) redisv9.ProcessPipelineHook {
	return next
}

func (s *scriptedAutoClaim) ProcessHook(next redisv9.ProcessHook) redisv9.ProcessHook {
	return func(ctx context.Context, cmd redisv9.Cmder) error {
		if cmd.Name() != "xautoclaim" {
			return next(ctx, cmd)
		}
		xcmd, ok := cmd.(*redisv9.XAutoClaimCmd)
		if !ok {
			return next(ctx, cmd)
		}
		start := ""
		if args := cmd.Args(); len(args) >= 6 {
			start, _ = args[5].(string)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, start)
		page := autoClaimPage{next: "0-0"}
		if len(s.pages) > 0 {
			page = s.pages[0]
			s.pages = s.pages[1:]
		}
		xcmd.SetVal(page.messages, page.next)
		return nil
	}
}

func (s *scriptedAutoClaim) seenStarts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.calls))
	copy(out, s.calls)
	return out
}

// TestClaimPending_ContinuesAfterEmptyPage 验证空页仍沿非 0-0 游标继续认领
func TestClaimPending_ContinuesAfterEmptyPage(t *testing.T) {
	c, _, cleanup := newTestConsumer(t)
	defer cleanup()

	seedPendingMessage(t, c, "200-1", "late")
	script := &scriptedAutoClaim{
		pages: []autoClaimPage{
			{next: "200-0"},
			{
				messages: []redisv9.XMessage{{
					ID:     "200-1",
					Values: map[string]any{PayloadField: "late"},
				}},
				next: "0-0",
			},
		},
	}
	c.client.AddHook(script)

	var got []string
	var mu sync.Mutex
	c.claimPending(context.Background(), func(_ context.Context, entry Entry) HandleResult {
		mu.Lock()
		got = append(got, entry.ID)
		mu.Unlock()
		return HandleRetry
	})

	if len(got) != 1 || got[0] != "200-1" {
		t.Fatalf("应认领空页之后的消息，实际 %v", got)
	}
	starts := script.seenStarts()
	if len(starts) != 2 || starts[0] != "0-0" || starts[1] != "200-0" {
		t.Fatalf("应按游标继续，实际调用起点 %v", starts)
	}
}

// TestClaimPending_StopsWhenCursorDoesNotAdvance 验证游标不前进时停止，避免空转
func TestClaimPending_StopsWhenCursorDoesNotAdvance(t *testing.T) {
	c, _, cleanup := newTestConsumer(t)
	defer cleanup()

	script := &scriptedAutoClaim{
		pages: []autoClaimPage{
			{next: "5-0"},
			{next: "5-0"},
			{
				messages: []redisv9.XMessage{{
					ID:     "9-0",
					Values: map[string]any{PayloadField: "should-not-run"},
				}},
				next: "0-0",
			},
		},
	}
	c.client.AddHook(script)

	called := false
	c.claimPending(context.Background(), func(context.Context, Entry) HandleResult {
		called = true
		return HandleRetry
	})

	if called {
		t.Fatal("游标没有前进时不应继续认领后续页")
	}
	if starts := script.seenStarts(); len(starts) != 2 {
		t.Fatalf("游标停滞应在第二次调用后停止，实际 %v", starts)
	}
}

// TestFinalizeHandleResult 验证各 HandleResult 的收尾行为
func TestFinalizeHandleResult(t *testing.T) {
	c, client, cleanup := newTestConsumer(t)
	defer cleanup()
	ctx := context.Background()
	entry := Entry{Stream: "s", ID: "1-1", Values: map[string]string{PayloadField: "v"}}
	seedPendingMessage(t, c, entry.ID, "v")

	shouldAck, err := c.finalizeHandleResult(ctx, entry, HandleAck, 1)
	if err != nil || !shouldAck {
		t.Fatalf("HandleAck 应纳入确认: %v %v", shouldAck, err)
	}

	shouldAck, err = c.finalizeHandleResult(ctx, entry, HandleRetry, 1)
	if err != nil || shouldAck {
		t.Fatalf("HandleRetry 应保留 PEL: %v %v", shouldAck, err)
	}

	shouldAck, err = c.finalizeHandleResult(ctx, entry, HandleResult(99), 1)
	if err != nil || shouldAck {
		t.Fatalf("未知结果应按 Retry 保留 PEL: %v %v", shouldAck, err)
	}

	shouldAck, err = c.finalizeHandleResult(ctx, entry, HandleDead, 1)
	if err != nil || shouldAck {
		t.Fatalf("HandleDead 不应再次批量确认: %v %v", shouldAck, err)
	}
	if pending, err := client.XPending(ctx, "s", "g").Result(); err != nil || pending.Count != 0 {
		t.Fatalf("死信转存后应立即确认: %+v %v", pending, err)
	}
	if n := streamLen(t, client, "s_dead"); n != 1 {
		t.Fatalf("死信 stream 应有 1 条消息，实际 %d", n)
	}

	// 服务不可用时 HandleDead 写入失败：保留 PEL 且不报错
	_ = client.Close()
	shouldAck, err = c.finalizeHandleResult(ctx, entry, HandleDead, 1)
	if err != nil || shouldAck {
		t.Fatalf("死信写入失败应保留 PEL: %v %v", shouldAck, err)
	}
}

// TestAckWithRetry_Branches 验证 XACK 的不可恢复、取消与重试耗尽分支
func TestAckWithRetry_Branches(t *testing.T) {
	c, _, cleanup := newTestConsumer(t)
	defer cleanup()
	ctx := context.Background()

	// 未创建消费组时 XACK 返回 NOGROUP → 不可恢复 → 立即放弃返回 nil
	if err := c.ackWithRetry(ctx, delivery{id: "1-1", attempt: 1}); err != nil {
		t.Fatalf("NOGROUP 应立即放弃返回 nil: %v", err)
	}

	// 上下文取消应原样返回
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := c.ackWithRetry(canceled, delivery{id: "1-1", attempt: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消上下文应返回 Canceled，实际 %v", err)
	}

	// 连不上 Redis 时重试耗尽后放弃。关掉客户端会被当成不可恢复错误，不会退避。
	c.client = unreachableRedis()
	defer func() { _ = c.client.Close() }()
	start := time.Now()
	if err := c.ackWithRetry(ctx, delivery{id: "1-1", attempt: 1}); err != nil {
		t.Fatalf("重试耗尽应返回 nil: %v", err)
	}
	if elapsed := time.Since(start); elapsed < ackRetryInitialDelay {
		t.Fatalf("应经历多轮退避重试，实际耗时 %v", elapsed)
	}
}

// TestPublisherAsyncMethodsSyncFallback 验证同步发布器的 Async 方法退化为同步发送
func TestPublisherAsyncMethodsSyncFallback(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	pub := NewPublisher(client, RuntimeConfig{})
	ctx := context.Background()

	if err := pub.AddAsync(ctx, "s", map[string]string{PayloadField: "v1"}); err != nil {
		t.Fatalf("AddAsync 失败: %v", err)
	}
	if err := pub.AddBytesAsync(ctx, "s", []byte("v2")); err != nil {
		t.Fatalf("AddBytesAsync 失败: %v", err)
	}
	if err := pub.AddJSONAsync(ctx, "s", map[string]string{"k": "v3"}); err != nil {
		t.Fatalf("AddJSONAsync 失败: %v", err)
	}
	if n := streamLen(t, client, "s"); n != 3 {
		t.Fatalf("期望 3 条消息，实际 %d 条", n)
	}

	// 关闭后各入口均拒绝
	if err := pub.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}
	if _, err := pub.Add(ctx, "s", map[string]string{PayloadField: "v"}); err == nil {
		t.Fatal("关闭后 Add 应返回错误")
	}
	if err := pub.AddAsync(ctx, "s", map[string]string{PayloadField: "v"}); err == nil {
		t.Fatal("关闭后 AddAsync 应返回错误")
	}
	if err := pub.AddBytesAsync(ctx, "s", []byte("v")); err == nil {
		t.Fatal("关闭后 AddBytesAsync 应返回错误")
	}
	if err := pub.AddJSONAsync(ctx, "s", "v"); err == nil {
		t.Fatal("关闭后 AddJSONAsync 应返回错误")
	}
}

// TestPublisherInputGuards 验证发布入参校验
func TestPublisherInputGuards(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	pub := NewPublisher(client, RuntimeConfig{})
	ctx := context.Background()

	if _, err := pub.Add(ctx, "  ", map[string]string{PayloadField: "v"}); err == nil {
		t.Fatal("空 stream 应返回错误")
	}
	if _, err := pub.Add(ctx, "s", nil); err == nil {
		t.Fatal("空 values 应返回错误")
	}
	if _, err := pub.AddBytes(ctx, "s", nil); err == nil {
		t.Fatal("nil payload 应返回错误")
	}
	if _, err := pub.AddJSON(ctx, "s", nil); err == nil {
		t.Fatal("nil value 应返回错误")
	}
	if _, err := pub.AddJSON(ctx, "s", map[string]any{"ch": make(chan int)}); err == nil {
		t.Fatal("不可序列化对象应返回错误")
	}

	// KeyPrefix 拼接
	prefixed := NewPublisher(client, RuntimeConfig{KeyPrefix: "rs:", DefaultMaxLen: 100})
	if _, err := prefixed.Add(ctx, "orders", map[string]string{PayloadField: "v"}); err != nil {
		t.Fatalf("带前缀发布失败: %v", err)
	}
	if n := streamLen(t, client, "rs:orders"); n != 1 {
		t.Fatalf("带前缀的 stream 应有 1 条消息，实际 %d 条", n)
	}
}

// TestAsyncPublisherDelegationAndGuards 验证异步发布器的委派、守卫与无工作池降级
func TestAsyncPublisherDelegationAndGuards(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	syncPub := NewPublisher(client, RuntimeConfig{})
	// 无工作池：sendTimeout<=0 取默认值，Async 方法直接同步发送
	async := NewAsyncPublisher(syncPub, nil, 0)
	ctx := context.Background()

	if err := async.AddAsync(ctx, "s", map[string]string{PayloadField: "v1"}); err != nil {
		t.Fatalf("无工作池 AddAsync 应同步发送: %v", err)
	}
	if err := async.AddBytesAsync(ctx, "s", []byte("v2")); err != nil {
		t.Fatalf("无工作池 AddBytesAsync 应同步发送: %v", err)
	}
	if err := async.AddJSONAsync(ctx, "s", map[string]string{"k": "v3"}); err != nil {
		t.Fatalf("无工作池 AddJSONAsync 应同步发送: %v", err)
	}
	if _, err := async.Add(ctx, "s", map[string]string{PayloadField: "v4"}); err != nil {
		t.Fatalf("Add 委派失败: %v", err)
	}
	if _, err := async.AddJSON(ctx, "s", map[string]string{"k": "v5"}); err != nil {
		t.Fatalf("AddJSON 委派失败: %v", err)
	}
	if n := streamLen(t, client, "s"); n != 5 {
		t.Fatalf("期望 5 条消息，实际 %d 条", n)
	}

	// 入参守卫（入队前校验）
	if err := async.AddAsync(ctx, "  ", map[string]string{PayloadField: "v"}); err == nil {
		t.Fatal("空 stream 应返回错误")
	}
	if err := async.AddAsync(ctx, "s", nil); err == nil {
		t.Fatal("空 values 应返回错误")
	}
	if err := async.AddBytesAsync(ctx, "s", nil); err == nil {
		t.Fatal("nil payload 应返回错误")
	}
	if err := async.AddJSONAsync(ctx, "s", nil); err == nil {
		t.Fatal("nil value 应返回错误")
	}
	if err := async.AddJSONAsync(ctx, "s", map[string]any{"ch": make(chan int)}); err == nil {
		t.Fatal("不可序列化对象应返回错误")
	}

	// Close 排空工作池并释放底层发布者（无工作池时仅释放 sync）
	if err := async.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}
}

// TestMustNewComponents 验证 Fail Fast 构造的成功与失败路径
func TestMustNewComponents(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	components := MustNewComponents(t.Context(), Config{PublishWorker: PublishWorkerConfig{WorkNum: 1, Size: 8}}, client)
	if components == nil || components.Publisher == nil || components.Consumer == nil {
		t.Fatal("MustNewComponents 应返回完整组件")
	}
	if _, err := components.Publisher.AddJSON(context.Background(), "s", map[string]string{"k": "v"}); err != nil {
		t.Fatalf("组件应可用: %v", err)
	}
	if err := components.Close(); err != nil {
		t.Fatalf("关闭组件失败: %v", err)
	}

	defer func() {
		if recover() == nil {
			t.Fatal("nil client 应 panic")
		}
	}()
	MustNewComponents(t.Context(), Config{}, nil)
}

// TestNewComponentsNilClient 验证装配阶段对 nil client 的校验
func TestNewComponentsNilClient(t *testing.T) {
	if _, err := NewComponents(t.Context(), Config{}, nil); err == nil {
		t.Fatal("nil client 应返回错误")
	}
}

// TestComponentsCloseNilSafe 验证 nil 组件的关闭安全
func TestComponentsCloseNilSafe(t *testing.T) {
	var c *Components
	if err := c.Close(); err != nil {
		t.Fatalf("nil 组件关闭应返回 nil: %v", err)
	}
}

// TestBuildPublishWorkerConfigDefaults 验证工作池配置默认值与透传
func TestBuildPublishWorkerConfigDefaults(t *testing.T) {
	def := buildPublishWorkerConfig(PublishWorkerConfig{})
	if def.WorkNum != defaultPublishWorkerNum || def.Size != defaultPublishWorkerSize {
		t.Fatalf("默认工作池配置期望 %d/%d，实际 %d/%d", defaultPublishWorkerNum, defaultPublishWorkerSize, def.WorkNum, def.Size)
	}

	custom := buildPublishWorkerConfig(PublishWorkerConfig{WorkNum: 2, Size: 16, SubmitTimeoutSeconds: 5})
	if custom.WorkNum != 2 || custom.Size != 16 || custom.SubmitTimeout != 5*time.Second {
		t.Fatalf("自定义工作池配置不符: %+v", custom)
	}
}

// xaddDeadlineHook 记下异步 XADD 使用的上下文截止时间
type xaddDeadlineHook struct {
	mu       sync.Mutex
	deadline time.Time
	ok       bool
	seen     chan struct{}
}

func (h *xaddDeadlineHook) DialHook(next redisv9.DialHook) redisv9.DialHook { return next }

func (h *xaddDeadlineHook) ProcessPipelineHook(next redisv9.ProcessPipelineHook) redisv9.ProcessPipelineHook {
	return next
}

func (h *xaddDeadlineHook) ProcessHook(next redisv9.ProcessHook) redisv9.ProcessHook {
	return func(ctx context.Context, cmd redisv9.Cmder) error {
		if cmd.Name() == "xadd" {
			if deadline, ok := ctx.Deadline(); ok {
				h.mu.Lock()
				h.deadline = deadline
				h.ok = true
				h.mu.Unlock()
			}
			select {
			case <-h.seen:
			default:
				close(h.seen)
			}
		}
		return next(ctx, cmd)
	}
}

// TestNewComponentsUsesConfiguredSendTimeout 验证装配把 send_timeout_seconds 用到异步 XADD
func TestNewComponentsUsesConfiguredSendTimeout(t *testing.T) {
	client, cleanup := redistest.NewClient(t)
	defer cleanup()

	hook := &xaddDeadlineHook{seen: make(chan struct{})}
	client.AddHook(hook)

	components, err := NewComponents(t.Context(), Config{
		PublishWorker: PublishWorkerConfig{WorkNum: 1, Size: 8, SendTimeoutSeconds: 2},
	}, client)
	if err != nil {
		t.Fatalf("NewComponents: %v", err)
	}
	defer func() { _ = components.Close() }()

	if err := components.Publisher.AddAsync(context.Background(), "orders", map[string]string{"k": "v"}); err != nil {
		t.Fatalf("AddAsync: %v", err)
	}
	select {
	case <-hook.seen:
	case <-time.After(2 * time.Second):
		t.Fatal("未观察到异步 XADD")
	}

	hook.mu.Lock()
	defer hook.mu.Unlock()
	if !hook.ok {
		t.Fatal("异步 XADD 没有截止时间")
	}
	remaining := time.Until(hook.deadline)
	if remaining < time.Second || remaining > 2*time.Second+200*time.Millisecond {
		t.Fatalf("XADD 剩余时间 %v，期望接近配置的 2 秒", remaining)
	}
}

// TestConfigValidatePrefixWarningBranch 验证前缀与负值校验分支
func TestConfigValidatePrefixWarningBranch(t *testing.T) {
	negative := int64(-1)
	if err := (Config{DefaultMaxLen: &negative}).Validate(); err == nil {
		t.Fatal("default_maxlen 为负应返回错误")
	}
	// 无冒号前缀仅告警不报错
	if err := (Config{KeyPrefix: "rs"}).Validate(); err != nil {
		t.Fatalf("无冒号前缀不应报错: %v", err)
	}
}

func TestNewConsumerManager_NilClientPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("nil client 应 panic")
		}
	}()
	NewConsumerManager(nil, RuntimeConfig{})
}

func TestConsumerManager_RejectsBadStartAndClosed(t *testing.T) {
	client := redisv9.NewClient(&redisv9.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = client.Close() })

	m := NewConsumerManager(client, RuntimeConfig{})
	if m.stopTimeout != time.Duration(defaultStopTimeoutMS)*time.Millisecond {
		t.Fatalf("stopTimeout=%s", m.stopTimeout)
	}
	handler := func(context.Context, Entry) HandleResult { return HandleAck }
	ctx := context.Background()
	if err := m.Start(ctx, "id", GroupConfig{Stream: "s", Group: "g", Consumer: "c"}, nil); err == nil {
		t.Fatal("空 handler 应失败")
	}
	if err := m.Start(ctx, " ", GroupConfig{Stream: "s", Group: "g", Consumer: "c"}, handler); err == nil {
		t.Fatal("空消费者标识应失败")
	}
	if err := m.Start(ctx, "id", GroupConfig{Group: "g", Consumer: "c"}, handler); err == nil {
		t.Fatal("空 stream 应失败")
	}
	if err := m.Start(ctx, "id", GroupConfig{Stream: "s", Consumer: "c"}, handler); err == nil {
		t.Fatal("空 group 应失败")
	}
	if err := m.Start(ctx, "id", GroupConfig{Stream: "s", Group: "g"}, handler); err == nil {
		t.Fatal("空 consumer 应失败")
	}
	if err := m.Stop("missing"); err != nil {
		t.Fatal(err)
	}

	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, "id", GroupConfig{Stream: "s", Group: "g", Consumer: "c"}, handler); err == nil {
		t.Fatal("关闭后不应再启动")
	}

	entry := &consumerEntry{done: make(chan struct{})}
	m.entries["gone"] = entry
	m.finish("gone", entry)
	if _, ok := m.entries["gone"]; ok {
		t.Fatal("退出后应清理登记")
	}
}

func TestConsumerManager_RejectsDuplicateID(t *testing.T) {
	client := redisv9.NewClient(&redisv9.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = client.Close() })
	m := NewConsumerManager(client, RuntimeConfig{StopTimeout: time.Second})
	m.entries["id"] = &consumerEntry{done: make(chan struct{})}
	err := m.Start(context.Background(), "id", GroupConfig{Stream: "s", Group: "g", Consumer: "c"}, func(context.Context, Entry) HandleResult {
		return HandleAck
	})
	if err == nil {
		t.Fatal("重复消费者标识应失败")
	}
}

func TestClaimPendingRecoversPanicAndStops(t *testing.T) {
	c := &consumer{cfg: resolvedGroupConfig{logicalStream: "s", group: "g"}}
	// nil 客户端触发认领阶段 panic，不应影响读循环后续处理。
	c.claimPending(context.Background(), func(context.Context, Entry) HandleResult { return HandleAck })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.run(ctx, func(context.Context, Entry) HandleResult { return HandleAck }); !errors.Is(err, context.Canceled) {
		t.Fatalf("run 取消后应退出: %v", err)
	}
}

func TestRun_StopsWhenReadRetryContextEnds(t *testing.T) {
	client := redisv9.NewClient(&redisv9.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = client.Close() })
	c := &consumer{
		client: client,
		cfg: resolvedGroupConfig{
			streamKey:     "s",
			group:         "g",
			consumer:      "c",
			count:         1,
			block:         time.Second,
			claimInterval: time.Hour,
			claimMinIdle:  time.Second,
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := c.run(ctx, func(context.Context, Entry) HandleResult { return HandleAck }); err == nil {
		t.Fatal("读失败退避期间上下文结束应返回错误")
	}
}

func TestMoveToDead_FailsWhenRedisDown(t *testing.T) {
	client := redisv9.NewClient(&redisv9.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	c := &consumer{
		client:  client,
		runtime: RuntimeConfig{DefaultMaxLen: 10},
		cfg:     resolvedGroupConfig{deadStreamKey: "s_dead", logicalStream: "s"},
	}
	if err := c.moveToDead(ctx, Entry{ID: "1-0", Stream: "s", Values: map[string]string{"k": "v"}}, 1); err == nil {
		t.Fatal("连不上 Redis 时写死信应失败")
	}
}

func seedPendingMessage(t *testing.T, c *consumer, id, payload string) redisv9.XMessage {
	t.Helper()
	ctx := context.Background()
	if err := c.ensureGroup(ctx, "0"); err != nil {
		t.Fatal(err)
	}
	if err := c.client.XAdd(ctx, &redisv9.XAddArgs{Stream: c.cfg.streamKey, ID: id, Values: map[string]string{PayloadField: payload}}).Err(); err != nil {
		t.Fatal(err)
	}
	return readPendingMessage(t, c)
}

func readPendingMessage(t *testing.T, c *consumer) redisv9.XMessage {
	t.Helper()
	rows, err := c.client.XReadGroup(context.Background(), &redisv9.XReadGroupArgs{Streams: []string{c.cfg.streamKey, ">"}, Group: c.cfg.group, Consumer: c.cfg.consumer, Count: 1, Block: -1}).Result()
	if err != nil || len(rows) != 1 || len(rows[0].Messages) != 1 {
		t.Fatalf("读取投递失败: %+v %v", rows, err)
	}
	return rows[0].Messages[0]
}

func TestLateDeliveryCannotFinalizeReclaimedMessage(t *testing.T) {
	for _, tc := range []struct {
		name, owner  string
		result       HandleResult
		acknowledged bool
	}{
		{"dead-after-ack", "c2", HandleDead, true},
		{"dead-after-reclaim", "c2", HandleDead, false},
		{"ack-after-reclaim", "c2", HandleAck, false},
		{"same-consumer-new-attempt", "c1", HandleDead, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, client, cleanup := newTestConsumer(t)
			defer cleanup()
			ctx := context.Background()
			msg := seedPendingMessage(t, c, "1-1", "v")
			err := c.processMessages(ctx, func(ctx context.Context, e Entry) HandleResult {
				claimed, err := client.XClaim(ctx, &redisv9.XClaimArgs{Stream: "s", Group: "g", Consumer: tc.owner, Messages: []string{e.ID}}).Result()
				if err != nil || len(claimed) != 1 {
					t.Fatalf("认领失败: %v %v", claimed, err)
				}
				if tc.acknowledged {
					if n, err := client.XAck(ctx, "s", "g", e.ID).Result(); err != nil || n != 1 {
						t.Fatalf("新消费者确认失败: %d %v", n, err)
					}
				}
				return tc.result
			}, []redisv9.XMessage{msg})
			if err != nil {
				t.Fatal(err)
			}
			if n := streamLen(t, client, "s_dead"); n != 0 {
				t.Fatalf("过期投递写入了 %d 条死信", n)
			}
			pending, err := client.XPendingExt(ctx, &redisv9.XPendingExtArgs{Stream: "s", Group: "g", Start: "-", End: "+", Count: 1}).Result()
			if err != nil {
				t.Fatal(err)
			}
			if tc.acknowledged {
				if len(pending) != 0 {
					t.Fatalf("新投递已确认: %+v", pending)
				}
			} else if len(pending) != 1 || pending[0].Consumer != tc.owner || pending[0].RetryCount != 2 {
				t.Fatalf("新投递应继续待确认: %+v", pending)
			}
		})
	}
}

func TestDeadLetterWriteFailureKeepsPending(t *testing.T) {
	c, client, cleanup := newTestConsumer(t)
	defer cleanup()
	ctx := context.Background()
	msg := seedPendingMessage(t, c, "1-1", "v")
	if err := client.Set(ctx, "s_dead", "wrong-type", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := c.processMessages(ctx, func(context.Context, Entry) HandleResult { return HandleDead }, []redisv9.XMessage{msg}); err != nil {
		t.Fatal(err)
	}
	if p, err := client.XPending(ctx, "s", "g").Result(); err != nil || p.Count != 1 {
		t.Fatalf("死信失败丢失待确认消息: %+v %v", p, err)
	}
}

func TestDeadLetterPreservesFirstAndCurrentSource(t *testing.T) {
	c, client, cleanup := newTestConsumer(t)
	defer cleanup()
	ctx := context.Background()
	msg := seedPendingMessage(t, c, "1-1", "original")
	var origin any
	for i, dest := range []string{"dead1", "dead2", "dead3"} {
		c.cfg.deadStreamKey = dest
		if err := c.processMessages(ctx, func(context.Context, Entry) HandleResult { return HandleDead }, []redisv9.XMessage{msg}); err != nil {
			t.Fatal(err)
		}
		rows, err := client.XRange(ctx, dest, "-", "+").Result()
		if err != nil || len(rows) != 1 {
			t.Fatalf("第 %d 次转存失败: %v %v", i+1, rows, err)
		}
		fields := rows[0].Values
		want, err := json.Marshal(deadMeta{OriginalID: msg.ID, Stream: c.cfg.logicalStream})
		if err != nil || fields[DeadMetaField] != string(want) || fields[PayloadField] != "original" {
			t.Fatalf("当前来源错误: %v %v", fields, err)
		}
		if i == 0 {
			origin = fields[DeadMetaField]
		} else if fields[DeadOriginField] != origin || len(fields) != 3 {
			t.Fatalf("首跳来源丢失或元数据无界增长: %v", fields)
		}
		c.cfg.streamKey, c.cfg.logicalStream = dest, dest
		if err := c.ensureGroup(ctx, "0"); err != nil {
			t.Fatal(err)
		}
		msg = readPendingMessage(t, c)
	}
}

func TestWideDeadLetterPreservesBinaryFieldsAcrossHops(t *testing.T) {
	c, client, done := newTestConsumer(t)
	defer done()
	ctx := context.Background()
	if err := c.ensureGroup(ctx, "0"); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{PayloadField: "body", "binary\xff": "\x00\xff\xfe"}
	for i := 0; i < 4100; i++ {
		values["attr-"+strconv.Itoa(i)] = strconv.Itoa(i)
	}
	if _, err := NewPublisher(client, RuntimeConfig{}).Add(ctx, "s", values); err != nil {
		t.Fatal(err)
	}
	msg := readPendingMessage(t, c)
	var origin string
	for _, dest := range []string{"dead1", "dead2"} {
		c.cfg.deadStreamKey = dest
		called := false
		err := c.processMessages(ctx, func(_ context.Context, e Entry) HandleResult {
			called = true
			delete(e.Values, DeadMetaField)
			delete(e.Values, DeadOriginField)
			if !maps.Equal(e.Values, values) {
				t.Fatalf("转存前后字段不一致: got=%d want=%d", len(e.Values), len(values))
			}
			e.Values["attr-0"] = "mutated"
			return HandleDead
		}, []redisv9.XMessage{msg})
		if err != nil || !called {
			t.Fatalf("消费失败: called=%v err=%v", called, err)
		}
		if p, err := client.XPending(ctx, c.cfg.streamKey, "g").Result(); err != nil || p.Count != 0 {
			t.Fatalf("转存后待确认记录未清空: %+v %v", p, err)
		}
		if n := streamLen(t, client, dest); n != 1 {
			t.Fatalf("期望恰好 1 条死信，实际 %d", n)
		}
		c.cfg.streamKey, c.cfg.logicalStream = dest, dest
		if err := c.ensureGroup(ctx, "0"); err != nil {
			t.Fatal(err)
		}
		msg = readPendingMessage(t, c)
		if msg.Values[DeadFieldsField] == nil || msg.Values[PayloadField] != "body" {
			t.Fatal("大消息缺少扩展字段或正文")
		}
		fields := stringifyValues(msg.Values)
		if fields[DeadMetaField] == "" {
			t.Fatal("当前死信缺少来源")
		}
		if origin == "" {
			origin = fields[DeadMetaField]
		} else if fields[DeadOriginField] != origin {
			t.Fatal("首跳来源丢失")
		}
		delete(fields, DeadMetaField)
		delete(fields, DeadOriginField)
		if !maps.Equal(fields, values) {
			t.Fatalf("%s 转存丢失原始字段", dest)
		}
	}
}
