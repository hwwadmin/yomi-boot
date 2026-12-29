package app

import (
	"errors"
	"fmt"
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
	ErrBusy       = errors.New("RESOURCE_BUSY")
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

func protect(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			if cause, ok := v.(error); ok {
				err = fmt.Errorf("panic: %w", cause)
			} else {
				err = fmt.Errorf("panic: %v", v)
			}
		}
	}()
	return fn()
}
