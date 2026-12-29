package publishqueue

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/worker"
)

type observedPool struct {
	worker.WorkerService
	closing chan struct{}
}

func (p *observedPool) Drain(ctx context.Context) error {
	close(p.closing)
	return p.WorkerService.Drain(ctx)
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
		if err := q.Drain(t.Context()); err != nil {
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
		go func() { done <- q.Drain(t.Context()) }()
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

func TestDrainDeadlineCancelsSendAndWaitsForReturn(t *testing.T) {
	for _, backend := range []string{"direct", "channel", "ants"} {
		t.Run(backend, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var pool worker.WorkerService
				var err error
				cfg := worker.WorkConfig{Name: "deadline", WorkNum: 1, Size: 2}
				switch backend {
				case "channel":
					pool, err = worker.NewWorker(cfg, t.Context())
				case "ants":
					pool, err = worker.NewAntsWorker(cfg, t.Context())
				}
				if err != nil {
					t.Fatal(err)
				}
				if pool != nil {
					pool.Start()
				}
				q := New(pool, time.Minute)
				started, exited := make(chan struct{}), make(chan struct{})
				submitted := make(chan error, 1)
				go func() {
					submitted <- q.Submit(t.Context(), func(ctx context.Context) error {
						close(started)
						<-ctx.Done()
						time.Sleep(time.Second)
						close(exited)
						return nil
					})
				}()
				<-started
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				if err := q.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 3*time.Second {
					t.Fatal(err, time.Since(start))
				}
				select {
				case <-exited:
				default:
					t.Fatal("send still running")
				}
				if err := <-submitted; err != nil {
					t.Fatal(err)
				}
				if err := q.Close(); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}
