package telemetry

import (
	"sync"
	"testing"
	"time"
)

func TestRuntimeMetersAreIndependent(t *testing.T) {
	var a, b Meter
	first := a.Bind(t.Context())
	second := b.Bind(first)
	if From(t.Context()) != nil || From(first) != &a || From(second) != &b {
		t.Fatal("meter escaped its context")
	}
	a.TrackPool(func() (int64, time.Duration) { return 7, 2 * time.Second })
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			From(first).KafkaRetries.Add(1)
			From(second).StreamRetries.Add(1)
			_ = a.Snapshot()
		})
	}
	group.Wait()
	if got := a.Snapshot(); got != (Snapshot{KafkaRetries: 32, DBWaitCount: 7, DBWaitTime: 2 * time.Second}) {
		t.Fatal(got)
	}
	if got := b.Snapshot(); got != (Snapshot{StreamRetries: 32}) {
		t.Fatal(got)
	}
}
