package logger

import (
	"context"
	"log/slog"
	"runtime"
	"time"
)

// Debug 输出 Debug 级别日志。有链路时写入 traceparent。
func Debug(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, LevelDebug, msg, keysAndValues...)
}

// DebugWithoutCtx 输出 Debug 级别日志（无请求上下文，仅用于启动等场景）
func DebugWithoutCtx(msg string, keysAndValues ...any) {
	write(context.Background(), LevelDebug, msg, keysAndValues...)
}

// Info 输出 Info 级别日志。有链路时写入 traceparent。
func Info(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, LevelInfo, msg, keysAndValues...)
}

// InfoWithoutCtx 输出 Info 级别日志（无请求上下文，仅用于启动等场景）
func InfoWithoutCtx(msg string, keysAndValues ...any) {
	write(context.Background(), LevelInfo, msg, keysAndValues...)
}

// Warn 输出 Warn 级别日志。有链路时写入 traceparent。
func Warn(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, LevelWarn, msg, keysAndValues...)
}

// WarnWithoutCtx 输出 Warn 级别日志（无请求上下文，仅用于启动等场景）
func WarnWithoutCtx(msg string, keysAndValues ...any) {
	write(context.Background(), LevelWarn, msg, keysAndValues...)
}

// Error 输出 Error 级别日志。有链路时写入 traceparent。
func Error(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, LevelError, msg, keysAndValues...)
}

// ErrorWithoutCtx 输出 Error 级别日志（无请求上下文，仅用于启动等场景）
func ErrorWithoutCtx(msg string, keysAndValues ...any) {
	write(context.Background(), LevelError, msg, keysAndValues...)
}

// Access 写入 access 文件日志（不进入 info/error/debug 文件）
func Access(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, LevelAccess, msg, keysAndValues...)
}

func write(ctx context.Context, level Level, msg string, kv ...any) {
	kv = fieldsWithTrace(ctx, Masking(ctx).MaskKV(kv...))
	if dispatch(ctx, level, msg, kv) {
		return
	}
	severity := slog.LevelInfo
	switch level {
	case LevelDebug:
		severity = slog.LevelDebug
	case LevelWarn:
		severity = slog.LevelWarn
	case LevelError:
		severity = slog.LevelError
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h := fromContext(ctx)
	if h == nil {
		slog.Default().Log(ctx, severity, msg, kv...)
		return
	}
	file, console := h.files[level], h.console
	if level == LevelAccess && !h.cfg.Access.ToConsole {
		console = nil
	}
	enabled := func(out slog.Handler) bool { return out != nil && out.Enabled(ctx, severity) }
	if !enabled(file) && !enabled(console) {
		return
	}
	var pc [1]uintptr
	runtime.Callers(3, pc[:])
	record := slog.NewRecord(time.Now().In(h.location), severity, msg, pc[0])
	// 始终成对添加字段，避免业务值中的 slog.Attr 改变键值结构。
	for i := 0; i < len(kv); i += 2 {
		record.AddAttrs(slog.Any(kv[i].(string), kv[i+1]))
	}
	if enabled(file) {
		_ = file.Handle(ctx, record)
	}
	if enabled(console) {
		_ = console.Handle(ctx, record)
	}
}
