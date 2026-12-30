// Package meter 维护单个应用的扩展指标。指标名使用固定常量，不得包含请求数据。
package meter

import (
	"context"
	"maps"
	"sync"
)

type contextKey struct{}

// Sample 的数值单位由指标名标明，时间统一使用秒。
type Sample struct {
	Value   float64
	Counter bool
}

type Snapshot map[string]Sample

// Meter 的零值可并发使用。每个 Runtime 拥有一个实例。
type Meter struct {
	mu      sync.Mutex
	samples Snapshot
	readers map[string]func() Sample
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

func (m *Meter) Add(name string, n uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.samples == nil {
		m.samples = make(Snapshot)
	}
	m.samples[name] = Sample{Value: m.samples[name].Value + float64(n), Counter: true}
}

func (m *Meter) Set(name string, value float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.samples == nil {
		m.samples = make(Snapshot)
	}
	m.samples[name] = Sample{Value: value}
}

// Observe 注册按需读取的内存统计。回调在锁外调用，须并发安全且不执行 I/O。
func (m *Meter) Observe(name string, read func() Sample) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readers == nil {
		m.readers = make(map[string]func() Sample)
	}
	m.readers[name] = read
}

func (m *Meter) Snapshot() Snapshot {
	m.mu.Lock()
	out := make(Snapshot, len(m.samples)+len(m.readers))
	maps.Copy(out, m.samples)
	readers := maps.Clone(m.readers)
	m.mu.Unlock()
	for name, read := range readers {
		out[name] = read()
	}
	return out
}
