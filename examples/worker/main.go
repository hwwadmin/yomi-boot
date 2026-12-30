// 从仓库根目录运行 go run ./examples/worker，按 Ctrl+C 停止领取任务。
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/task"
)

func start(_ context.Context, tasks task.Group) error {
	return tasks.Loop("tick", func(w task.Work) error {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-w.Intake.Done():
				return nil
			case <-ticker.C:
				done, ok := w.Admit()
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
	return app.New(app.Options{}, func(_ context.Context, r *app.Runtime) error {
		r.Manage("worker", app.Hooks{Entry: true, Start: start})
		return nil
	}).Run(ctx)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
