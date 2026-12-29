package outbox

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/worker"
	"github.com/hwwadmin/yomi-boot/plugin"
)

type drainUnit struct {
	*plugin.Resource
	processor   *Processor
	requestStop func(error)
}

func (u *drainUnit) Start(ctx context.Context, g plugin.Tasks) error {
	return g.Loop("tick", func(w plugin.Work) error {
		entered := make(chan struct{})
		if err := u.processor.worker.TrySubmit(func(active context.Context) error { close(entered); <-active.Done(); return active.Err() }); err != nil {
			return err
		}
		<-entered
		u.requestStop(nil)
		return nil
	})
}
func (u *drainUnit) Drain(ctx context.Context) error { return u.processor.Drain(ctx) }
func TestOutboxDrainUsesApplicationDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, err := worker.NewWorker(worker.WorkConfig{Name: "close-test", WorkNum: 1, Size: 2}, context.Background())
		if err != nil {
			t.Fatal(err)
		}
		w.Start()
		p := &Processor{worker: w}
		u := &drainUnit{Resource: &plugin.Resource{Open: func(context.Context, plugin.Scope) error { return nil }}, processor: p}
		b := app.New(app.Options{ShutdownTimeout: 30 * time.Second})
		if err = b.Use(plugin.Fixed("outbox", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return u }})); err != nil {
			t.Fatal(err)
		}
		r, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		u.requestStop = r.RequestStop
		start := time.Now()
		err = r.Run(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) || r.Snapshot().State != app.Failed || time.Since(start) != 15*time.Second || len(r.Snapshot().Busy) != 0 {
			t.Fatal(time.Since(start), err, r.Snapshot())
		}
		w.Wait()
	})
}
