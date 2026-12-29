// 从仓库根目录运行 go run ./examples/worker，按 Ctrl+C 停止领取任务。
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/plugin"
)

type worker struct{}

func (worker) Init(context.Context, plugin.Scope) error { return nil }
func (worker) Close(context.Context) error              { return nil }

func (worker) Start(_ context.Context, tasks plugin.Tasks) error {
	return tasks.Loop("tick", func(w plugin.Work) error {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-w.Intake.Done():
				return nil
			case <-ticker.C:
				done, ok := w.AwaitAdmission()
				if !ok {
					return nil
				}
				func() {
					defer done()
					process(w.Active)
				}()
			}
		}
	})
}

func process(ctx context.Context) {
	if ctx.Err() == nil {
		log.Print("tick")
	}
}

func run(ctx context.Context) error {
	b := app.New(app.Options{})
	if err := b.Use(plugin.Fixed("worker", plugin.Spec{
		Entry:   plugin.Worker,
		Enabled: true, New: func() plugin.Unit { return worker{} },
	})); err != nil {
		return err
	}
	r, err := b.Build(ctx)
	if err != nil {
		return err
	}
	return r.Run(ctx)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
