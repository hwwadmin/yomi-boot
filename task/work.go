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
	Intake         context.Context
	Active         context.Context
	PauseCount     func() uint64 // 在途批次用它识别两次准入之间已经结束的暂停。
	AwaitResume    func() error  // 可选。关键依赖恢复或停止领取时唤醒。
	Admit          func() (done func(), ok bool)
}

// WaitForIntake 在领取消息或尝试加锁前等待恢复。停机时立即退出。
func (w Work) WaitForIntake() error {
	if w.AwaitResume != nil {
		return w.AwaitResume()
	}
	return w.Intake.Err()
}

// AwaitAdmission 用于已经拉取消息的消费者。暂时降级时保留消息并等待，停机时放弃准入。
func (w Work) AwaitAdmission() (func(), bool) {
	for {
		done, ok := w.Admit()
		if ok || w.AwaitResume == nil {
			return done, ok
		}
		if w.AwaitResume() != nil {
			return nil, false
		}
	}
}

// Loops 登记常驻循环。由上层控制开门、取消与退出等待。
type Loops interface {
	Loop(string, func(Work) error) error
}
