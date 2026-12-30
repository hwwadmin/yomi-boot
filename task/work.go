// Package task 提供可由轮询、消息和 HTTP 共同使用的工作上下文。
package task

import (
	"context"
	"time"
)

// Work 将停止领取和中断在途工作分开。成功 Admit 后调用方必须释放计数。
type Work struct {
	// MaxIntakeBlock 是无法即时中断的单次领取操作上限。0 表示无宿主限制。
	MaxIntakeBlock time.Duration
	Intake         context.Context               // 停收时取消，用于领取下一项工作。
	Active         context.Context               // 排空结束后取消，用于完成已准入的工作。
	Admit          func() (done func(), ok bool) // 只有应用运行中才能取得准入。
}

// Loops 登记常驻循环。由上层控制开门、取消与退出等待。
type Loops interface {
	Loop(string, func(Work) error) error
}
