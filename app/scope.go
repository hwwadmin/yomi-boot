package app

import (
	"fmt"
	"slices"
	"sync"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// 每次 Init 使用独立暂存区。Init 完成后封闭，未完成的实例不能污染下一节点。
type scope struct {
	mu      sync.Mutex
	spec    plugin.Spec
	inputs  map[capability.Port]any
	outputs map[capability.Port]any
	failed  error
}

func (s *scope) Lookup(p capability.Port) (any, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outputs == nil {
		return nil, false, ErrState
	}
	if !slices.Contains(s.spec.Requires, p) && !slices.Contains(s.spec.Optional, p) {
		s.failed = fmt.Errorf("%w: undeclared dependency %s", ErrContract, p)
		return nil, false, s.failed
	}
	v, ok := s.inputs[p]
	if ok && p.Grouped() {
		v = slices.Clone(v.([]any))
	}
	return v, ok, nil
}

func (s *scope) Publish(p capability.Port, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outputs == nil {
		return ErrState
	}
	if !slices.Contains(s.spec.Provides, p) || !p.Accepts(v) || s.outputs[p] != nil {
		s.failed = fmt.Errorf("%w: undeclared, invalid or duplicate output %s", ErrContract, p)
		return s.failed
	}
	s.outputs[p] = v
	return nil
}

func (s *scope) finish(commit bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outputs == nil {
		return ErrState
	}
	defer func() { s.outputs = nil; s.inputs = nil }()
	if !commit || s.failed != nil {
		return s.failed
	}
	for _, p := range s.spec.Provides {
		if _, ok := s.outputs[p]; !ok {
			return fmt.Errorf("%w: missing output %s", ErrContract, p)
		}
	}
	for p, v := range s.outputs {
		if p.Grouped() {
			items, _ := s.inputs[p].([]any)
			s.inputs[p] = append(items, v)
		} else {
			s.inputs[p] = v
		}
	}
	return nil
}
