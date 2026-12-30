package plugin

import (
	"context"
	"errors"

	"github.com/hwwadmin/yomi-boot/capability"
)

// StartFunc 在 Start 中登记常驻任务。长期工作应使用 Tasks 提供的上下文。
type StartFunc func(context.Context, Tasks) error

// Job 为只借用依赖的 Worker 绑定启动函数。bind 在 Init 执行，返回的函数不应保存 Scope。
func Job(id string, needs []capability.Port, bind func(Scope) StartFunc) Definition {
	return Fixed(id, JobSpec(needs, bind))
}

// JobSpec 用于按配置选择的 Worker，与 Job 共享入口及任务登记约束。
func JobSpec(needs []capability.Port, bind func(Scope) StartFunc) Spec {
	return Spec{
		Mode:     ModeEnabled,
		Entry:    Worker,
		Requires: needs,
		New:      func() Unit { return &job{bind: bind} },
	}
}

type job struct {
	bind  func(Scope) StartFunc
	start StartFunc
}

func (j *job) Init(_ context.Context, s Scope) error {
	if j.bind != nil {
		j.start = j.bind(s)
	}
	if j.start == nil {
		return errors.New("plugin: missing job start function")
	}
	return nil
}

func (j *job) Start(ctx context.Context, g Tasks) error { return j.start(ctx, g) }
func (*job) Close(context.Context) error                { return nil }
