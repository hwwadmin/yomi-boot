package event

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/event/cfg"
	"github.com/hwwadmin/yomi-boot/component/common/event/repo"
	"github.com/hwwadmin/yomi-boot/component/common/roundrobin"
	"github.com/hwwadmin/yomi-boot/component/core/task"
)

type (
	lockMethods = distlock.Lock
	delayedLock struct {
		lockMethods
		entered, canceled, release chan struct{}
	}
)

func (l *delayedLock) GetLock(string, ...distlock.LockOption) distlock.Lock { return l }

func (l *delayedLock) TryLock(ctx context.Context) (bool, error) {
	close(l.entered)
	<-ctx.Done()
	close(l.canceled)
	<-l.release
	return false, ctx.Err()
}

func TestStandaloneSchedulerWaitsForPoller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &delayedLock{entered: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
		runtime := cfg.Runtime{ServiceName: "orders", InboxEnabled: true, InboxCleanup: cfg.CleanupRuntime{
			Enabled: true, Frequency: time.Hour, Retention: 24 * time.Hour, BatchSize: 100, MaxBatches: 2,
		}}
		s := &Scheduler{cfg: runtime, lockFactory: l, skipInboxReplay: true, retentionCleaner: NewRetentionCleaner(runtime, nil, &repo.InboxRepo{})}
		if err := s.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		<-l.entered
		done := make(chan error, 1)
		go func() { done <- s.Close() }()
		<-l.canceled
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Close returned before TryLock exited: %v", err)
		default:
		}
		close(l.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStandaloneJoinsLoopFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, late := errors.New("failed"), errors.New("cleanup")
	g := localLoops{
		{"first", func(task.Work) error { return first }},
		{"second", func(w task.Work) error { <-w.Intake.Done(); return late }},
	}
	wait := g.start(ctx, cancel)
	if err := wait(); !errors.Is(err, first) || !errors.Is(err, late) {
		t.Fatal(err)
	}
}

func TestEmptySchedulerCannotStart(t *testing.T) {
	s := &Scheduler{cfg: cfg.Runtime{InboxEnabled: true}, skipInboxReplay: true, lockFactory: stubDistLockFactory{}}
	if err := s.Start(t.Context()); !errors.Is(err, ErrNoTasks) {
		t.Fatal(err)
	}
	if err := s.Prepare(t.Context(), roundrobin.Managed(&localLoops{})); !errors.Is(err, ErrNoTasks) || s.started || s.runCtx != nil {
		t.Fatal(err)
	}
}
