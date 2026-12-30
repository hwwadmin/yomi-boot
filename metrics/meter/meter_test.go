package meter

import (
	"maps"
	"sync"
	"testing"
)

func TestRuntimeMetersAreIndependent(t *testing.T) {
	var a, b Meter
	first := a.Bind(t.Context())
	second := b.Bind(first)
	if From(t.Context()) != nil || From(first) != &a || From(second) != &b {
		t.Fatal("meter escaped its context")
	}
	a.Observe("size", func() Sample { return Sample{Value: 7} })
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			From(first).Add("retries", 1)
			From(second).Add("retries", 1)
			_ = a.Snapshot()
		})
	}
	group.Wait()
	if got := a.Snapshot(); !maps.Equal(got, Snapshot{"retries": {32, true}, "size": {7, false}}) {
		t.Fatal(got)
	}
	if got := b.Snapshot(); !maps.Equal(got, Snapshot{"retries": {32, true}}) {
		t.Fatal(got)
	}
}
