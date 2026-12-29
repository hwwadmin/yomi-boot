// Package httprecord 提供 HTTP 访问记录采集与处理能力
//
// @author zwei
package httprecord

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"github.com/hwwadmin/yomi-boot/component/core/accesslog"

	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
	"github.com/hwwadmin/yomi-boot/internal/telemetry"
)

// MemoryHttpRecordService 通过进程内内存队列异步处理 HTTP 访问记录
type MemoryHttpRecordService struct {
	queue  chan *accesslog.Record
	ctx    context.Context
	cancel context.CancelFunc

	consumerMu     sync.Mutex
	stats          MemoryStats
	consumerDone   chan struct{}
	sealed         bool
	consumerCancel context.CancelFunc
}

// MemoryStats 在任一快照内满足 Accepted = Pending + Processing + Succeeded + Failed + Discarded。
type MemoryStats struct {
	Accepted, RejectedFull, RejectedClosed            int64
	Pending, Processing, Succeeded, Failed, Discarded int64
}

func (s *MemoryHttpRecordService) Stats() MemoryStats {
	s.consumerMu.Lock()
	defer s.consumerMu.Unlock()
	return s.stats
}

var _ accesslog.Service = (*MemoryHttpRecordService)(nil)

// NewMemoryHttpRecordService 创建内存队列 HTTP 访问记录服务
// queueSize 为必填容量，须大于 0，缺失时启动期 fail-fast
func NewMemoryHttpRecordService(queueSize int) *MemoryHttpRecordService {
	if queueSize <= 0 {
		panic("httprecord: NewMemoryHttpRecordService queueSize 必须大于 0")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &MemoryHttpRecordService{
		queue:  make(chan *accesslog.Record, queueSize),
		ctx:    ctx,
		cancel: cancel,
	}
}

// Handle 将访问记录非阻塞写入内存队列；队列满或已关闭时直接丢弃并打 Warn
func (s *MemoryHttpRecordService) Handle(ctx context.Context, record *accesslog.Record) {
	defer func() {
		if r := recover(); r != nil {
			logger.Warn(ctx, "HTTP 访问记录内存队列入队 panic", "panic", r)
		}
	}()

	if s == nil || record == nil {
		return
	}

	s.consumerMu.Lock()
	defer s.consumerMu.Unlock()
	if s.sealed || s.ctx.Err() != nil {
		s.stats.RejectedClosed++
		if m := telemetry.From(ctx); m != nil {
			m.RecordRejected.Add(1)
		}
		logger.Warn(ctx, "HTTP 访问记录内存队列已关闭，已丢弃",
			traceid.Traceparent, record.TraceParent,
			"path", record.Path,
			"method", record.Method,
		)
		return
	}

	// 记录异步消费，调用方在 Handle 返回后可以复用结构体和请求头。
	snapshot := *record
	snapshot.RequestHeaders = maps.Clone(record.RequestHeaders)
	select {
	case s.queue <- &snapshot:
		s.stats.Accepted++
		s.stats.Pending++
	default:
		s.stats.RejectedFull++
		if m := telemetry.From(ctx); m != nil {
			m.RecordRejected.Add(1)
		}
		logger.Warn(ctx, "HTTP 访问记录内存队列已满，已丢弃",
			traceid.Traceparent, record.TraceParent,
			"path", record.Path,
			"method", record.Method,
			"queueCap", cap(s.queue),
		)
	}
}

// Close 停止接收新记录并取消消费侧；不等待、不排空队列
func (s *MemoryHttpRecordService) Close() {
	if s == nil {
		return
	}
	s.consumerMu.Lock()
	defer s.consumerMu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	if s.consumerCancel != nil {
		s.consumerCancel()
	}
	// 所有尚未被 worker 认领的条目在强停时统一计为丢弃。
	s.stats.Discarded += s.stats.Pending
	s.stats.Pending = 0
}

// Drain 封闭写入并等待消费端完成。与 Handle 使用同一把锁，避免关闭时仍有生产者写入。
func (s *MemoryHttpRecordService) Drain(ctx context.Context) error {
	s.consumerMu.Lock()
	if !s.sealed {
		s.sealed = true
		close(s.queue)
	}
	s.consumerMu.Unlock()
	if err := s.Wait(ctx); err != nil {
		return err
	}
	stats := s.Stats()
	if stats.Pending+stats.Discarded > 0 {
		return fmt.Errorf("httprecord: pending=%d discarded=%d", stats.Pending, stats.Discarded)
	}
	return nil
}

// Wait 只在所有 worker 已经退出后返回成功。
func (s *MemoryHttpRecordService) Wait(ctx context.Context) error {
	s.consumerMu.Lock()
	done := s.consumerDone
	s.consumerMu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
