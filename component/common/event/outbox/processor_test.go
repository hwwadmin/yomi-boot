// Package outbox 的发件箱抓取与发送容量测试
//
// @author zwei
package outbox

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	kg "github.com/segmentio/kafka-go"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/kafkaadapter"
	"github.com/hwwadmin/yomi-boot/component/common/event/model"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/component/common/kafka/kafkatest"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake/snowflaketest"
	"github.com/hwwadmin/yomi-boot/component/common/worker"
)

// stubWorker 仅实现容量查询所需方法的工作池桩
type stubWorker struct {
	pending   int
	submitErr error
}

// Start 空实现
func (s *stubWorker) Start() {}

// Submit 空实现
func (s *stubWorker) Submit(worker.WorkerHandler) error { return nil }

// SubmitContext 空实现
func (s *stubWorker) SubmitContext(context.Context, worker.WorkerHandler) error { return nil }

// TrySubmit 返回预设错误，默认成功
func (s *stubWorker) TrySubmit(worker.WorkerHandler) error { return s.submitErr }

// Pending 返回预设的待处理任务数
func (s *stubWorker) Pending() int { return s.pending }

// Close 空实现
func (s *stubWorker) Close() error { return nil }

// Wait 空实现
func (s *stubWorker) Drain(context.Context) error { return s.Close() }

func (s *stubWorker) Wait() {}

// TestProcessorAvailableCapacity 验证发送队列可用容量的计算与下限保护
func TestProcessorAvailableCapacity(t *testing.T) {
	cases := []struct {
		name    string
		queue   int
		pending int
		want    int
	}{
		{name: "empty", queue: 256, pending: 0, want: 256},
		{name: "partially used", queue: 256, pending: 156, want: 100},
		{name: "full", queue: 256, pending: 256, want: 0},
		{name: "over capacity", queue: 256, pending: 300, want: 0},
		{name: "zero queue", queue: 0, pending: 0, want: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &Processor{queueSize: tc.queue, worker: &stubWorker{pending: tc.pending}}
			if got := p.Capacity(); got != tc.queue {
				t.Fatalf("Capacity 期望 %d，实际 %d", tc.queue, got)
			}
			if got := p.Pending(); got != tc.pending {
				t.Fatalf("Pending 期望 %d，实际 %d", tc.pending, got)
			}
			if got := p.AvailableCapacity(); got != tc.want {
				t.Fatalf("AvailableCapacity 期望 %d，实际 %d", tc.want, got)
			}
		})
	}
}

// newTestProcessor 构造带真实仓储与指定工作池的发送处理器
func newTestProcessor(
	t *testing.T,
	w worker.WorkerService,
	pub wire.Transport,
) (*Processor, *sql.DB, func()) {
	t.Helper()
	poolDB, outboxRepo, dlqRepo, cleanup := newOutboxTestDB(t)
	runner := tx.NewLocalRunner(poolDB)
	p := &Processor{
		cfg:        cfg.Runtime{ServiceName: "svc"},
		outboxRepo: outboxRepo,
		dlq:        NewDlqHandler(cfg.Runtime{ServiceName: "svc"}, outboxRepo, dlqRepo, pub, runner, snowflaketest.NewTestGenerator()),
		transport:  pub,
		txExecutor: runner,
		worker:     w,
		queueSize:  256,
	}
	return p, poolDB, cleanup
}

// mustInsertFetched 写入一条 FETCHED 状态的发件箱记录并返回
func mustInsertFetched(t *testing.T, poolDB *sql.DB, id int64, eventID string) model.SysEventOutbox {
	t.Helper()
	fetchTime := time.Now().Add(-time.Minute)
	row := model.SysEventOutbox{
		ServiceName: "svc", EventID: eventID, Topic: "topic",
		Status: model.OutboxStatusFetched, FetchTime: &fetchTime,
	}
	row.ID = id
	if err := dbtest.Insert(poolDB, &row); err != nil {
		t.Fatalf("初始化发件箱数据失败: %v", err)
	}
	return row
}

// TestProcessorNilSafe 验证空处理器的容量查询不 panic
func TestProcessorNilSafe(t *testing.T) {
	var p *Processor
	if got := p.Capacity(); got != 0 {
		t.Fatalf("nil 处理器 Capacity 期望 0，实际 %d", got)
	}
	if got := p.Pending(); got != 0 {
		t.Fatalf("nil 处理器 Pending 期望 0，实际 %d", got)
	}
	if got := p.AvailableCapacity(); got != 0 {
		t.Fatalf("nil 处理器 AvailableCapacity 期望 0，实际 %d", got)
	}
}

// TestNewProcessorValidation 验证必填依赖校验
func TestProcessorKeepsFailureAndDeadLetterAtomic(t *testing.T) {
	db, r, d, done := newOutboxTestDB(t)
	defer done()
	ctx := context.Background()
	runtime := cfg.Runtime{ServiceName: "svc", SentThreadCount: 1}
	pub := &stubPublisher{err: errors.New("send failed")}
	idErr := errors.New("DLQ ID unavailable")
	runner := tx.NewLocalRunner(db)
	other := dbtest.OtherPool(t)
	dlq := NewDlqHandler(runtime, r, d, pub, runner, errIDGen{err: idErr})
	reject := func(handler *DlqHandler, exec tx.Executor) {
		t.Helper()
		p, err := NewProcessor(runtime, r, handler, pub, exec, ctx)
		if p != nil {
			if closeErr := p.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
		}
		if !errors.Is(err, ErrTransactionMismatch) {
			t.Fatalf("未拦截错误事务根: %v", err)
		}
	}
	reject(dlq, tx.NewLocalRunner(other))
	reject(NewDlqHandler(runtime, r, repo.NewOutboxDlqRepo(other), pub, runner, nil), runner)
	reject(NewDlqHandler(runtime, r, d, pub, tx.NewLocalRunner(other), nil), runner)

	row := model.SysEventOutbox{ID: 120, ServiceName: "svc", Topic: "orders", EventID: "failed", Status: model.OutboxStatusPending}
	if err := r.Insert(ctx, &row); err != nil {
		t.Fatal(err)
	}
	ids, token, err := r.MarkFetchedBatch(ctx, []int64{row.ID}, time.Now().Add(-10*time.Minute))
	if err != nil || len(ids) != 1 || token == "" {
		t.Fatalf("认领失败: %v", err)
	}
	row.FetchToken = token
	row.Status = model.OutboxStatusFetched
	for _, tc := range []struct {
		exec tx.Executor
		want error
	}{{passthroughExecutor{}, ErrTransactionMismatch}, {runner, idErr}} {
		p, err := NewProcessor(runtime, r, dlq, pub, tc.exec, ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = p.push(ctx, row)
		if closeErr := p.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if !errors.Is(err, tc.want) {
			t.Fatalf("推送失败应返回 %v，实际 %v", tc.want, err)
		}
		var current model.SysEventOutbox
		if err := dbtest.Read(db, &current, "delete_time IS NULL AND id=?", row.ID); err != nil || current.Status != model.OutboxStatusFetched {
			t.Fatalf("写死信失败不应独立提交状态: %+v err=%v", current, err)
		}
		if current.FetchToken == "" || current.FetchToken == row.FetchToken || current.FetchTime == nil || current.FetchTime.Before(time.Now().Add(-time.Minute)) {
			t.Fatalf("出队应换发令牌并刷新认领时间: %+v", current)
		}
		row = current
	}
	if n, err := r.ResetFetchedTimeout(ctx, "svc", time.Now().Add(-5*time.Minute), 20); err != nil || n != 0 {
		t.Fatalf("刷新认领时间后不应提前回收: n=%d err=%v", n, err)
	}
	if n, err := r.ResetFetchedTimeout(ctx, "svc", time.Now().Add(5*time.Minute), 20); err != nil || n != 1 {
		t.Fatalf("已认领消息应能回收: n=%d err=%v", n, err)
	}
}

func TestNewProcessorValidation(t *testing.T) {
	ctx := context.Background()
	runtime := cfg.Runtime{ServiceName: "svc"}
	pub := &stubPublisher{}
	_, outboxRepo, dlqRepo, cleanup := newOutboxTestDB(t)
	defer cleanup()
	dlq := NewDlqHandler(runtime, outboxRepo, dlqRepo, pub, passthroughExecutor{}, snowflaketest.NewTestGenerator())

	if _, err := NewProcessor(runtime, nil, dlq, pub, passthroughExecutor{}, ctx); err == nil {
		t.Fatal("outboxRepo 为空应返回错误")
	}
	if _, err := NewProcessor(runtime, outboxRepo, nil, pub, passthroughExecutor{}, ctx); err == nil {
		t.Fatal("dlq 为空应返回错误")
	}
	if _, err := NewProcessor(runtime, outboxRepo, dlq, nil, passthroughExecutor{}, ctx); err == nil {
		t.Fatal("transport 为空应返回错误")
	}
	if _, err := NewProcessor(runtime, outboxRepo, dlq, pub, nil, ctx); err == nil {
		t.Fatal("txExecutor 为空应返回错误")
	}
}

// TestNewProcessorAndClose 验证正常创建与幂等关闭
func TestNewProcessorAndClose(t *testing.T) {
	_, outboxRepo, dlqRepo, cleanup := newOutboxTestDB(t)
	defer cleanup()

	p, err := NewProcessor(
		cfg.Runtime{ServiceName: "svc"},
		outboxRepo,
		NewDlqHandler(cfg.Runtime{ServiceName: "svc"}, outboxRepo, dlqRepo, &stubPublisher{}, passthroughExecutor{}, snowflaketest.NewTestGenerator()),
		&stubPublisher{},
		passthroughExecutor{},
		context.Background(),
	)
	if err != nil {
		t.Fatalf("创建处理器失败: %v", err)
	}
	if p.Capacity() != 256 {
		t.Fatalf("默认队列容量期望 256，实际 %d", p.Capacity())
	}
	if closeErr := p.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if closeErr := p.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
}

// TestProcessorPush 验证推送成功回写与失败写死信
func TestProcessorPush(t *testing.T) {
	ctx := context.Background()

	t.Run("推送成功", func(t *testing.T) {
		pub := &stubPublisher{}
		p, poolDB, cleanup := newTestProcessor(t, &syncWorker{}, pub)
		defer cleanup()
		row := mustInsertFetched(t, poolDB, 1, "event-1")

		if err := p.push(ctx, row); err != nil {
			t.Fatalf("推送不应报错: %v", err)
		}
		if pub.calls() != 1 {
			t.Fatalf("期望推送 1 次，实际 %d 次", pub.calls())
		}
		var stored model.SysEventOutbox
		if err := dbtest.Read(poolDB, &stored, "delete_time IS NULL AND id=?", row.ID); err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		if stored.Status != model.OutboxStatusSentSuccess || stored.SentTime == nil {
			t.Fatalf("发件箱应回写为发送成功: %+v", stored)
		}
	})

	t.Run("推送失败写死信", func(t *testing.T) {
		pub := &stubPublisher{err: errors.New("boom")}
		p, poolDB, cleanup := newTestProcessor(t, &syncWorker{}, pub)
		defer cleanup()
		row := mustInsertFetched(t, poolDB, 1, "event-1")

		if err := p.push(ctx, row); err == nil {
			t.Fatal("推送失败应返回错误")
		}
		var stored model.SysEventOutbox
		if err := dbtest.Read(poolDB, &stored, "delete_time IS NULL AND id=?", row.ID); err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		if stored.Status != model.OutboxStatusSentFail {
			t.Fatalf("发件箱应标记为发送失败，实际 %s", stored.Status)
		}
		var dlqRows []model.SysEventOutboxDlq
		if err := dbtest.Read(poolDB, &dlqRows, "delete_time IS NULL"); err != nil {
			t.Fatalf("查询死信失败: %v", err)
		}
		if len(dlqRows) != 1 || dlqRows[0].EventOutboxID != 1 || dlqRows[0].ErrorMsg != "boom" {
			t.Fatalf("推送失败应写死信: %+v", dlqRows)
		}
	})

	t.Run("推送失败但状态已变化跳过死信", func(t *testing.T) {
		pub := &stubPublisher{err: errors.New("boom")}
		p, poolDB, cleanup := newTestProcessor(t, &syncWorker{}, pub)
		defer cleanup()
		row := model.SysEventOutbox{
			ServiceName: "svc", EventID: "event-1", Topic: "topic", Status: model.OutboxStatusSentSuccess,
		}
		row.ID = 1
		if err := dbtest.Insert(poolDB, &row); err != nil {
			t.Fatalf("初始化发件箱数据失败: %v", err)
		}

		// 模拟已取得发送权后、发送期间状态被其他任务改变。
		if err := p.publishClaimed(ctx, row); err == nil {
			t.Fatal("推送失败应返回错误")
		}
		var dlqCount int64
		if err := poolDB.QueryRow("SELECT COUNT(*) FROM t_sys_event_outbox_dlq WHERE delete_time IS NULL").Scan(&dlqCount); err != nil {
			t.Fatalf("查询死信失败: %v", err)
		}
		if dlqCount != 0 {
			t.Fatalf("状态已变化不应写死信，实际 %d 条", dlqCount)
		}
	})
}

// TestProcessorMarkSentSuccessWithRetry 验证回写重试的短路成功与重试耗尽
func TestProcessorMarkSentSuccessWithRetry(t *testing.T) {
	t.Run("状态已非 FETCHED 跳过回写", func(t *testing.T) {
		p, poolDB, cleanup := newTestProcessor(t, &syncWorker{}, &stubPublisher{})
		defer cleanup()
		row := model.SysEventOutbox{
			ServiceName: "svc", EventID: "event-1", Topic: "topic", Status: model.OutboxStatusPending,
		}
		row.ID = 1
		if err := dbtest.Insert(poolDB, &row); err != nil {
			t.Fatalf("初始化发件箱数据失败: %v", err)
		}
		if !p.markSentSuccessWithRetry(context.Background(), &row, time.Now()) {
			t.Fatal("状态已变化时应返回 true 并跳过回写")
		}
	})

	t.Run("持续失败重试耗尽", func(t *testing.T) {
		p := &Processor{
			cfg:        cfg.Runtime{ServiceName: "svc"},
			outboxRepo: repo.NewOutboxRepo(newDeadDB(t)),
			transport:  &stubPublisher{},
			txExecutor: passthroughExecutor{},
		}
		row := model.SysEventOutbox{ServiceName: "svc", EventID: "event-1", Topic: "topic", Status: model.OutboxStatusFetched}
		row.ID = 1
		if p.markSentSuccessWithRetry(context.Background(), &row, time.Now()) {
			t.Fatal("数据库不可用时回写应重试耗尽返回 false")
		}
	})
}

// TestProcessorOffer 验证单条提交的推送与拒绝恢复分支
func TestProcessorOffer(t *testing.T) {
	ctx := context.Background()

	t.Run("推送成功", func(t *testing.T) {
		pub := &stubPublisher{}
		p, poolDB, cleanup := newTestProcessor(t, &syncWorker{}, pub)
		defer cleanup()
		row := mustInsertFetched(t, poolDB, 1, "event-1")

		p.Offer(ctx, row)
		var stored model.SysEventOutbox
		if err := dbtest.Read(poolDB, &stored, "delete_time IS NULL AND id=?", row.ID); err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		if stored.Status != model.OutboxStatusSentSuccess {
			t.Fatalf("提交后应推送成功，实际 %s", stored.Status)
		}
	})

	t.Run("队列满恢复 PENDING", func(t *testing.T) {
		pub := &stubPublisher{}
		p, poolDB, cleanup := newTestProcessor(t, &fullWorker{}, pub)
		defer cleanup()
		row := mustInsertFetched(t, poolDB, 1, "event-1")

		p.Offer(ctx, row)
		var stored model.SysEventOutbox
		if err := dbtest.Read(poolDB, &stored, "delete_time IS NULL AND id=?", row.ID); err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		if stored.Status != model.OutboxStatusPending || stored.FetchTime != nil {
			t.Fatalf("队列满应恢复为 PENDING: %+v", stored)
		}
		if pub.calls() != 0 {
			t.Fatalf("队列满不应推送，实际推送 %d 次", pub.calls())
		}
	})

	t.Run("不可恢复错误仅记录", func(t *testing.T) {
		pub := &stubPublisher{}
		p, poolDB, cleanup := newTestProcessor(t, &errWorker{err: errors.New("boom")}, pub)
		defer cleanup()
		row := mustInsertFetched(t, poolDB, 1, "event-1")

		p.Offer(ctx, row)
		var stored model.SysEventOutbox
		if err := dbtest.Read(poolDB, &stored, "delete_time IS NULL AND id=?", row.ID); err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		if stored.Status != model.OutboxStatusFetched || stored.FetchTime == nil {
			t.Fatalf("不可恢复错误不应恢复状态: %+v", stored)
		}
	})
}

// TestProcessorOfferBatch 验证批量提交与被拒事件的统一恢复
func TestProcessorOfferBatch(t *testing.T) {
	ctx := context.Background()

	t.Run("空批次直接返回", func(t *testing.T) {
		p := &Processor{}
		p.OfferBatch(ctx, nil)
	})

	t.Run("全部拒绝批量恢复", func(t *testing.T) {
		pub := &stubPublisher{}
		gate := &gateWorker{}
		p, poolDB, cleanup := newTestProcessor(t, gate, pub)
		defer cleanup()
		row1 := mustInsertFetched(t, poolDB, 1, "event-1")
		row2 := mustInsertFetched(t, poolDB, 2, "event-2")

		p.OfferBatch(ctx, []model.SysEventOutbox{row1, row2})
		if got := gate.rejectedCount(); got != 2 {
			t.Fatalf("期望拒绝 2 次，实际 %d 次", got)
		}
		var stored []model.SysEventOutbox
		if err := dbtest.Read(poolDB, &stored, "delete_time IS NULL"); err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		for i := range stored {
			if stored[i].Status != model.OutboxStatusPending {
				t.Fatalf("被拒事件应恢复为 PENDING，第 %d 条实际 %s", i, stored[i].Status)
			}
		}
	})

	t.Run("部分成功", func(t *testing.T) {
		pub := &stubPublisher{}
		gate := &gateWorker{accept: 1}
		p, poolDB, cleanup := newTestProcessor(t, gate, pub)
		defer cleanup()
		row1 := mustInsertFetched(t, poolDB, 1, "event-1")
		row2 := mustInsertFetched(t, poolDB, 2, "event-2")
		row3 := mustInsertFetched(t, poolDB, 3, "event-3")

		p.OfferBatch(ctx, []model.SysEventOutbox{row1, row2, row3})
		if pub.calls() != 1 {
			t.Fatalf("期望推送 1 次，实际 %d 次", pub.calls())
		}
		var stored model.SysEventOutbox
		if err := dbtest.Read(poolDB, &stored, "delete_time IS NULL AND id=?", 1); err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		if stored.Status != model.OutboxStatusSentSuccess {
			t.Fatalf("首个事件应推送成功，实际 %s", stored.Status)
		}
		var pendingCount int64
		if err := poolDB.QueryRow("SELECT COUNT(*) FROM t_sys_event_outbox WHERE delete_time IS NULL AND status = ?", model.OutboxStatusPending).Scan(&pendingCount); err != nil {
			t.Fatalf("查询发件箱失败: %v", err)
		}
		if pendingCount != 2 {
			t.Fatalf("被拒事件应恢复为 PENDING，实际 %d 条", pendingCount)
		}
	})
}

// TestShouldRestorePending 验证线程池可恢复错误的判断
func TestShouldRestorePending(t *testing.T) {
	if shouldRestorePending(nil) {
		t.Fatal("nil 错误不应恢复")
	}
	for _, msg := range []string{
		"worker.event.outbox.processor.queue_full",
		"worker.event.outbox.processor.not_run",
		"worker.event.outbox.processor.stopped",
	} {
		if !shouldRestorePending(errors.New(msg)) {
			t.Fatalf("错误 %q 应判定为可恢复", msg)
		}
	}
	if shouldRestorePending(errors.New("boom")) {
		t.Fatal("普通错误不应判定为可恢复")
	}
}

// TestProcessor_SubmitAndPushFailures 验证不可恢复的提交错误、恢复失败和推送后写库失败
func TestProcessor_SubmitAndPushFailures(t *testing.T) {
	ctx := context.Background()
	row := model.SysEventOutbox{ID: 1, EventID: "event-1", Topic: "topic"}
	dead := repo.NewOutboxRepo(newDeadDB(t))

	(&Processor{worker: &stubWorker{submitErr: errors.New("boom")}}).OfferBatch(ctx, []model.SysEventOutbox{row})

	(&Processor{
		worker:     &stubWorker{submitErr: errors.New("worker.queue_full")},
		outboxRepo: dead,
	}).OfferBatch(ctx, []model.SysEventOutbox{row})

	pub := &stubPublisher{err: errors.New("down")}
	p := &Processor{
		transport:  pub,
		txExecutor: passthroughExecutor{},
		outboxRepo: dead,
		dlq:        NewDlqHandler(cfg.Runtime{ServiceName: "svc"}, dead, repo.NewOutboxDlqRepo(newDeadDB(t)), pub, passthroughExecutor{}, nil),
	}
	if err := p.push(ctx, row); err == nil || pub.calls() != 0 {
		t.Fatalf("无法确认认领时不能发送: calls=%d err=%v", pub.calls(), err)
	}
	if err := p.publishClaimed(ctx, row); err == nil {
		t.Fatal("推送失败且状态回写失败时应返回错误")
	}
}

type pausedOutboxQueue struct {
	stubWorker
	task worker.WorkerHandler
}

func (w *pausedOutboxQueue) TrySubmit(task worker.WorkerHandler) error {
	w.task = task
	return nil
}

func TestProcessorRejectsQueuedTaskAfterReclaim(t *testing.T) {
	ctx := context.Background()
	w := &pausedOutboxQueue{}
	pub := &stubPublisher{}
	p, db, cleanup := newTestProcessor(t, w, pub)
	defer cleanup()
	r := p.outboxRepo
	row := model.SysEventOutbox{ID: 304, ServiceName: "svc", Topic: "orders", EventID: "order", Status: model.OutboxStatusPending}
	if err := r.Insert(ctx, &row); err != nil {
		t.Fatal(err)
	}
	claim := func(at time.Time) string {
		t.Helper()
		ids, token, err := r.MarkFetchedBatch(ctx, []int64{row.ID}, at)
		if err != nil || len(ids) != 1 || token == "" {
			t.Fatalf("认领失败: ids=%v err=%v", ids, err)
		}
		return token
	}
	row.FetchToken = claim(time.Now().Add(-time.Hour))
	row.Status = model.OutboxStatusFetched
	p.Offer(ctx, row)
	if w.task == nil {
		t.Fatal("未入队")
	}
	if n, err := r.ResetFetchedTimeout(ctx, "svc", time.Now().Add(-time.Minute), 10); err != nil || n != 1 {
		t.Fatalf("回收失败: %d %v", n, err)
	}
	row.FetchToken = claim(time.Now())
	if err := w.task(ctx); err != nil || pub.calls() != 0 {
		t.Fatalf("认领变化后旧任务仍发送: calls=%d err=%v", pub.calls(), err)
	}
	if err := p.push(ctx, row); err != nil {
		t.Fatal(err)
	}
	if err := w.task(ctx); err != nil || pub.calls() != 1 {
		t.Fatalf("已发送后旧任务仍发送: calls=%d err=%v", pub.calls(), err)
	}
	var saved model.SysEventOutbox
	if err := dbtest.Read(db, &saved, "delete_time IS NULL AND id=?", row.ID); err != nil || saved.Status != model.OutboxStatusSentSuccess {
		t.Fatalf("最终状态异常: %v %v", saved.Status, err)
	}
}

// broker 已确认但回写持续失败时允许补发，旧认领不能覆盖新状态。
func TestOutboxRecoveryAfterBrokerAck(t *testing.T) {
	ctx := t.Context()
	broker := kafkatest.NewMockBroker(t, kafkatest.SeedTopics(1, "topic"))
	pub := kafkatest.NewPublisher(t, broker)
	defer func() {
		if err := pub.Close(); err != nil {
			t.Error(err)
		}
	}()
	p, db, cleanup := newTestProcessor(t, &stubWorker{}, kafkaadapter.Transport{Sender: pub})
	defer cleanup()
	row := mustInsertFetched(t, db, 305, "recovery")
	unavailable := errors.New("writeback unavailable")
	var failures int
	dbtest.BeforeSQL(db, func(ctx context.Context, q string) error {
		if !strings.HasPrefix(q, "UPDATE ") {
			return nil
		}
		if strings.Contains(q, "sent_time=") && failures <= sentSuccessPersistRetryTimes {
			failures++
			return unavailable
		}
		return nil
	})
	if err := p.push(ctx, row); !errors.Is(err, unavailable) || failures != 1+sentSuccessPersistRetryTimes {
		t.Fatalf("failures=%d err=%v", failures, err)
	}
	var stalled model.SysEventOutbox
	if err := dbtest.Read(db, &stalled, "delete_time IS NULL AND id=?", row.ID); err != nil || stalled.Status != model.OutboxStatusFetched || stalled.FetchToken == "" {
		t.Fatalf("failed claim: %+v %v", stalled, err)
	}
	repo := p.outboxRepo
	if n, err := repo.ResetFetchedTimeout(ctx, row.ServiceName, time.Now().Add(time.Minute), 10); err != nil || n != 1 {
		t.Fatalf("reset: %d %v", n, err)
	}
	ids, token, err := repo.MarkFetchedBatch(ctx, []int64{row.ID}, time.Now())
	if err != nil || len(ids) != 1 || token == "" || token == stalled.FetchToken {
		t.Fatalf("reclaim: %v %v", ids, err)
	}
	if updated, err := repo.MarkSentSuccess(ctx, row.ID, time.Now(), stalled.FetchToken); err != nil || updated {
		t.Fatalf("stale write: %v %v", updated, err)
	}
	row.FetchToken = token
	if err = p.push(ctx, row); err != nil {
		t.Fatal(err)
	}
	var saved model.SysEventOutbox
	if err = dbtest.Read(db, &saved, "delete_time IS NULL AND id=?", row.ID); err != nil || saved.Status != model.OutboxStatusSentSuccess {
		t.Fatalf("final state: %+v %v", saved, err)
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := kg.DialLeader(probe, "tcp", broker.Addr(), row.Topic, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err = conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	end, err := conn.ReadLastOffset()
	if err != nil || end != 2 {
		t.Fatalf("broker end offset=%d err=%v", end, err)
	}
	t.Logf("writeback failures=%d broker end offset=%d status=%s", failures, end, saved.Status)
}
