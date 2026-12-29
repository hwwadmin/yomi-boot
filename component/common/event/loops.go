package event

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/hwwadmin/yomi-boot/component/core/task"
)

// localLoops 只用于独立运行。登记阶段不启动协程，启动回滚无需等待未放行的任务。
type localLoops []localLoop

type localLoop struct {
	name string
	run  func(task.Work) error
}

func (g *localLoops) Loop(name string, run func(task.Work) error) error {
	for _, l := range *g {
		if l.name == name {
			return fmt.Errorf("event: duplicate loop %q", name)
		}
	}
	*g = append(*g, localLoop{name, run})
	return nil
}

func (g localLoops) start(ctx context.Context, cancel context.CancelFunc) func() error {
	var wg sync.WaitGroup
	results := make([]error, len(g))
	for i, l := range g {
		wg.Go(func() {
			defer func() {
				if v := recover(); v != nil {
					results[i] = fmt.Errorf("event: %s panic: %v", l.name, v)
				}
				if results[i] != nil {
					cancel()
				}
			}()
			err := l.run(task.Work{Intake: ctx, Active: ctx})
			if ctx.Err() != nil && (err == nil || err == ctx.Err()) {
				return
			}
			if err == nil {
				err = errors.New("unexpected exit")
			}
			results[i] = fmt.Errorf("event: %s: %w", l.name, err)
		})
	}
	return func() error {
		wg.Wait()
		return errors.Join(results...)
	}
}
