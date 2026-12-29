package publishqueue

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/worker"
)

type observedPool struct {
	worker.WorkerService
	closing chan struct{}
}

func (p *observedPool) Close() error {
	close(p.closing)
	return p.WorkerService.Close()
}

func TestDrainFinishesAcceptedMessages(t *testing.T) {
	pool, err := worker.NewWorker(worker.WorkConfig{Name: "queue", WorkNum: 1, Size: 2}, t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pool.Start()
	closing := make(chan struct{})
	q := New(&observedPool{pool, closing}, time.Second)
	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer func() {
		unblock()
		if err := q.Drain(); err != nil {
			t.Error(err)
		}
	}()
	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err = q.Submit(request, func(context.Context) error { close(entered); <-release; return nil }); err != nil {
		t.Fatal(err)
	}
	<-entered
	result := make(chan error, 1)
	if err = q.Submit(request, func(active context.Context) error {
		if _, ok := active.Deadline(); !ok {
			t.Error("missing send deadline")
		}
		result <- active.Err()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- q.Drain() }()
	}
	<-closing
	if err = q.Submit(t.Context(), func(context.Context) error { return nil }); !errors.Is(err, ErrDrained) {
		t.Fatalf("late submission: %v", err)
	}
	select {
	case <-done:
		t.Fatal("drain returned during send")
	default:
	}
	unblock()
	for range 2 {
		if err = <-done; err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err = <-result:
		if err != nil {
			t.Fatalf("accepted send inherited request cancellation: %v", err)
		}
	default:
		t.Fatal("accepted send lost")
	}
}
