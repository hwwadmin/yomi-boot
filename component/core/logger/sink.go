package logger

import (
	"context"
	"fmt"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/masking"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
)

type Level string

const (
	LevelDebug  Level = "debug"
	LevelInfo   Level = "info"
	LevelWarn   Level = "warn"
	LevelError  Level = "error"
	LevelAccess Level = "access"
)

// Sink 接收已脱敏的键值对和当前链路。实现须允许并发调用，生命周期由提供者管理。
type Sink interface {
	Log(context.Context, Level, string, ...any)
}

// Binding 可作为 base.Log 发布。绑定只作用于当前上下文和由它派生的上下文。
type Binding struct {
	Sink    Sink
	Masking *masking.Service
}

func (b Binding) BindContext(ctx context.Context) context.Context {
	if b.Sink == nil {
		panic("logger: nil sink")
	}
	return context.WithValue(ctx, contextKey{}, b)
}

func bindingFrom(ctx context.Context) (Binding, bool) {
	if ctx == nil {
		return Binding{}, false
	}
	b, ok := ctx.Value(contextKey{}).(Binding)
	return b, ok
}

func dispatch(ctx context.Context, level Level, msg string, kv []any) bool {
	b, ok := bindingFrom(ctx)
	if !ok {
		return false
	}
	b.Sink.Log(ctx, level, msg, kv...)
	return true
}

// 优先使用上下文链路，否则保留调用方第一个非空 traceparent。
func fieldsWithTrace(ctx context.Context, kv []any) []any {
	if len(kv)%2 != 0 {
		kv = []any{"invalid_log_pairs", kv}
	}
	tp := traceid.FromContext(ctx)
	if len(kv) == 0 && tp == "" {
		return nil
	}
	fields := make([]any, 0, len(kv)+2)
	for i := 0; i < len(kv); i += 2 {
		key, ok := kv[i].(string)
		if !ok {
			key = fmt.Sprint(kv[i])
		}
		if key == traceid.Traceparent {
			if s, ok := kv[i+1].(string); ok && tp == "" && strings.TrimSpace(s) != "" {
				tp = s
			}
			continue
		}
		fields = append(fields, key, kv[i+1])
	}
	if tp != "" {
		fields = append(fields, traceid.Traceparent, tp)
	}
	return fields
}
