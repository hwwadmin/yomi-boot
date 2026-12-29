package task

import "context"

// Gate 为需要在就绪之前预留资源的任务提供登记和放行信号。
// Serve 必须在启动回滚时也运行，以便释放预留的资源。
type Gate interface {
	Intake() context.Context
	Ready() <-chan struct{}
	Serve(string, func(Work) error) error
}

func WaitReady(ctx context.Context, ready <-chan struct{}) error {
	select {
	case <-ready:
	case <-ctx.Done():
	}
	return ctx.Err()
}
