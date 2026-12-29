package roundrobin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/core/task"
)

// Schedule 把轮询定义与协程所有权分开。
type Schedule func(Config, Task, distlock.DistLockFactory) error

func Background(ctx context.Context) Schedule {
	return func(c Config, fn Task, f distlock.DistLockFactory) error { return Start(ctx, c, fn, f) }
}

// Managed 在启动时校验，应用就绪后才获取锁，持锁执行与最终解锁计为同一轮在途工作。
func Managed(group task.Loops) Schedule {
	return func(c Config, fn Task, f distlock.DistLockFactory) error {
		if err := validateStartArgs(c, fn, f); err != nil {
			return err
		}
		return group.Loop(c.Name, func(w task.Work) error {
			return loop(w.Intake, c, func() (bool, error) {
				done, ok := w.Admit()
				if !ok {
					return false, context.Canceled
				}
				defer done()
				return runTick(w.Active, c, fn, f)
			})
		})
	}
}
