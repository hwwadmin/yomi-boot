// Package telemetry 在单个应用内收集组件计数。独立使用组件时不需要安装采集器。
package telemetry

import (
	"context"
	"sync/atomic"
	"time"
)

type contextKey struct{}

type Meter struct {
	KafkaRetries, StreamRetries, LockLosses atomic.Uint64
	RecordRejected, RecordDiscarded         atomic.Uint64
	OutboxWait                              atomic.Int64
	pool                                    atomic.Value // func() (int64,time.Duration)，由主数据库插件安装。
}

// Snapshot 只包含数值。OutboxWait 取最近一轮查询中最老待发送记录的等待时长。
type Snapshot struct {
	KafkaRetries, StreamRetries, LockLosses uint64
	RecordRejected, RecordDiscarded         uint64
	OutboxWait                              time.Duration
	DBWaitCount                             int64
	DBWaitTime                              time.Duration
}

func (m *Meter) Bind(ctx context.Context) context.Context {
	return context.WithValue(ctx, contextKey{}, m)
}

func From(ctx context.Context) *Meter {
	if ctx == nil {
		return nil
	}
	m, _ := ctx.Value(contextKey{}).(*Meter)
	return m
}

// TrackPool 在读取快照时获取 database/sql 的内存统计，无需查询数据库。
func (m *Meter) TrackPool(read func() (int64, time.Duration)) { m.pool.Store(read) }

func (m *Meter) Snapshot() Snapshot {
	stats := Snapshot{
		KafkaRetries: m.KafkaRetries.Load(), StreamRetries: m.StreamRetries.Load(), LockLosses: m.LockLosses.Load(),
		RecordRejected: m.RecordRejected.Load(), RecordDiscarded: m.RecordDiscarded.Load(),
		OutboxWait: time.Duration(m.OutboxWait.Load()),
	}
	if read, ok := m.pool.Load().(func() (int64, time.Duration)); ok {
		stats.DBWaitCount, stats.DBWaitTime = read()
	}
	return stats
}
