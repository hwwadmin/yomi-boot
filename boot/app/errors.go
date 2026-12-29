package app

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	ErrDefinition = errors.New("DEFINITION_INVALID")
	ErrConfig     = errors.New("CONFIG_INVALID")
	ErrConflict   = errors.New("CAPABILITY_CONFLICT")
	ErrMissing    = errors.New("DEPENDENCY_MISSING")
	ErrCycle      = errors.New("DEPENDENCY_CYCLE")
	ErrContract   = errors.New("CONTRACT_VIOLATION")
	ErrState      = errors.New("STATE_INVALID")
	ErrPhase      = errors.New("PHASE_FAILED")
	ErrTaskExited = errors.New("TASK_EXITED")
	ErrBusy       = plugin.ErrBusy
)

// LifecycleError 同时保留稳定分类和底层错误，调用方可用 errors.Is/As 判断。
type LifecycleError struct {
	Code     error
	Phase    string
	PluginID string
	Cause    error
}

func (e *LifecycleError) Error() string {
	return fmt.Sprintf("%s [%s/%s]: %v", e.Code, e.Phase, e.PluginID, e.Cause)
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
	return onlyCause(err, context.Canceled)
}

func onlyCause(err, target error) bool {
	switch e := err.(type) {
	case *PanicError:
		return false
	case interface{ Unwrap() []error }:
		children := e.Unwrap()
		for _, child := range children {
			if !onlyCause(child, target) {
				return false
			}
		}
		return len(children) > 0
	case interface{ Unwrap() error }:
		return onlyCause(e.Unwrap(), target)
	default:
		return err == target
	}
}

// 已经返回的钩子可能只遇到内部请求超时。退出不明由显式信号、panic 或宿主截止判定。
func uncertain(ctx context.Context, err error) bool {
	_, panicked := errors.AsType[*PanicError](err)
	return panicked || errors.Is(err, ErrBusy) || (ctx.Err() != nil && errors.Is(err, ctx.Err()))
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
	for _, code := range []error{ErrContract, ErrTaskExited, ErrConfig, ErrPhase} {
		if errors.Is(err, code) {
			return code.Error()
		}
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
