package task

import "context"

// Gate 为需要在就绪之前预留资源的任务提供登记和放行信号。
// Serve 必须在启动回滚时也运行，以便释放预留的资源。
type Gate interface {
	Intake() context.Context
	Ready() <-chan struct{}
	Serve(string, func(Work) error) error
}

// WaitReady 等待应用放行。若同时收到取消信号，返回 ctx 的错误。
func WaitReady(ctx context.Context, ready <-chan struct{}) error {
	select {
	case <-ready:
	case <-ctx.Done():
	}
	return ctx.Err()
}

// Group 在启动期间登记任务。Serve 立即执行，Loop 等待应用就绪。
type Group interface {
	Gate
	Loops
	Active() context.Context
}
