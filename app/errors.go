package app

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
)

var (
	ErrConfig     = errors.New("CONFIG_INVALID")
	ErrContract   = errors.New("CONTRACT_VIOLATION")
	ErrState      = errors.New("STATE_INVALID")
	ErrPhase      = errors.New("PHASE_FAILED")
	ErrTaskExited = errors.New("TASK_EXITED")
	// ErrBusy 表示无法确认工作已结束，必须保留仍在使用的资源。
	ErrBusy = errors.New("RESOURCE_BUSY")
)

// LifecycleError 同时保留稳定分类和底层错误，调用方可用 errors.Is/As 判断。
type LifecycleError struct {
	Code     error
	Phase    string
	Resource string
	Cause    error
}

func (e *LifecycleError) Error() string {
	return fmt.Sprintf("%s [%s/%s]: %v", e.Code, e.Phase, e.Resource, e.Cause)
}
func (e *LifecycleError) Is(target error) bool { return e.Code == target }
func (e *LifecycleError) Unwrap() error        { return e.Cause }

// PanicError 保留原始错误及调用栈。只有显式诊断时才读取 Stack。
type PanicError struct {
	Cause error
	Stack []byte
}

func (e *PanicError) Error() string { return fmt.Sprintf("panic: %v", e.Cause) }
func (e *PanicError) Unwrap() error { return e.Cause }

// onlyCanceled 仅在所有分支都是正常取消时返回 true。合并的提交、冲刷错误必须上报。
func onlyCanceled(err error) bool {
	switch e := err.(type) {
	case *PanicError:
		return false
	case interface{ Unwrap() []error }:
		children := e.Unwrap()
		for _, child := range children {
			if !onlyCanceled(child) {
				return false
			}
		}
		return len(children) > 0
	case interface{ Unwrap() error }:
		return onlyCanceled(e.Unwrap())
	default:
		return err == context.Canceled
	}
}

// 已经返回的钩子可能只遇到内部请求超时。退出不明由显式信号、panic 或宿主截止判定。
func uncertain(ctx context.Context, err error) bool {
	_, panicked := errors.AsType[*PanicError](err)
	return panicked || (ctx.Err() != nil && errors.Is(err, ctx.Err()))
}

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	if _, ok := errors.AsType[*PanicError](err); ok {
		return "PANIC"
	}
	if errors.Is(err, ErrBusy) {
		return ErrBusy.Error()
	}
	if onlyCanceled(err) {
		return "CANCELED"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "TIMEOUT"
	}
	return ErrPhase.Error()
}

func protect(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			cause, ok := v.(error)
			if !ok {
				cause = fmt.Errorf("%v", v)
			}
			err = &PanicError{Cause: cause, Stack: debug.Stack()}
		}
	}()
	return fn()
}
