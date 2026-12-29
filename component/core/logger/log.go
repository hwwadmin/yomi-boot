package logger

import (
	"context"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Debug 输出 Debug 级别日志。有链路时写入 traceparent。
func Debug(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, zapcore.DebugLevel, msg, keysAndValues...)
}

// DebugWithoutCtx 输出 Debug 级别日志（无请求上下文，仅用于启动等场景）
func DebugWithoutCtx(msg string, keysAndValues ...any) {
	write(context.Background(), zapcore.DebugLevel, msg, keysAndValues...)
}

// Info 输出 Info 级别日志。有链路时写入 traceparent。
func Info(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, zapcore.InfoLevel, msg, keysAndValues...)
}

// InfoWithoutCtx 输出 Info 级别日志（无请求上下文，仅用于启动等场景）
func InfoWithoutCtx(msg string, keysAndValues ...any) {
	write(context.Background(), zapcore.InfoLevel, msg, keysAndValues...)
}

// Warn 输出 Warn 级别日志。有链路时写入 traceparent。
func Warn(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, zapcore.WarnLevel, msg, keysAndValues...)
}

// WarnWithoutCtx 输出 Warn 级别日志（无请求上下文，仅用于启动等场景）
func WarnWithoutCtx(msg string, keysAndValues ...any) {
	write(context.Background(), zapcore.WarnLevel, msg, keysAndValues...)
}

// Error 输出 Error 级别日志。有链路时写入 traceparent。
func Error(ctx context.Context, msg string, keysAndValues ...any) {
	write(ctx, zapcore.ErrorLevel, msg, keysAndValues...)
}

// ErrorWithoutCtx 输出 Error 级别日志（无请求上下文，仅用于启动等场景）
func ErrorWithoutCtx(msg string, keysAndValues ...any) {
	write(context.Background(), zapcore.ErrorLevel, msg, keysAndValues...)
}

// Access 写入 access 文件日志（不进入 info/error/debug 文件）
func Access(ctx context.Context, msg string, keysAndValues ...any) {
	keysAndValues = fieldsWithTrace(ctx, Masking(ctx).MaskKV(keysAndValues...))
	if dispatch(ctx, LevelAccess, msg, keysAndValues) {
		return
	}
	fields := kvToFields(keysAndValues...)
	accessLogger(ctx).Info(msg, fields...)
}

// write 写入指定级别日志。上下文有链路时写入那条 traceparent；没有时保留调用方传入的非空 traceparent。
func write(ctx context.Context, level zapcore.Level, msg string, keysAndValues ...any) {
	keysAndValues = fieldsWithTrace(ctx, Masking(ctx).MaskKV(keysAndValues...))
	if dispatch(ctx, Level(level.String()), msg, keysAndValues) {
		return
	}
	fields := kvToFields(keysAndValues...)

	switch level {
	case zapcore.DebugLevel:
		debugLogger(ctx).Debug(msg, fields...)
	case zapcore.InfoLevel:
		infoLogger(ctx).Info(msg, fields...)
	case zapcore.WarnLevel:
		infoLogger(ctx).Warn(msg, fields...)
	case zapcore.ErrorLevel:
		errorLogger(ctx).Error(msg, fields...)
	default:
		infoLogger(ctx).Warn(msg, append(fields, zap.String("unexpected_level", level.String()))...)
	}
}

// accessLogger 返回 access 文件 logger，未初始化时回退开发模式 logger
func accessLogger(ctx context.Context) *zap.Logger {
	if hub := fromContext(ctx); hub != nil && hub.access != nil {
		return hub.access
	}
	return fallbackLogger()
}

// infoLogger 返回 info 文件 logger（含控制台 Tee）
func infoLogger(ctx context.Context) *zap.Logger {
	if hub := fromContext(ctx); hub != nil && hub.info != nil {
		return hub.info
	}
	return fallbackLogger()
}

// errorLogger 返回 error 文件 logger（含控制台 Tee）
func errorLogger(ctx context.Context) *zap.Logger {
	if hub := fromContext(ctx); hub != nil && hub.errorL != nil {
		return hub.errorL
	}
	return fallbackLogger()
}

// debugLogger 返回 debug logger（文件或仅控制台）
func debugLogger(ctx context.Context) *zap.Logger {
	if hub := fromContext(ctx); hub != nil && hub.debug != nil {
		return hub.debug
	}
	return fallbackLogger()
}

// fallbackLogger 未 Init 时的开发模式兜底
func fallbackLogger() *zap.Logger {
	fallback, _ := zap.NewDevelopment()
	return fallback
}

// kvToFields 将 fieldsWithTrace 已规范化的键值对转为 zap.Field。
func kvToFields(keysAndValues ...any) []zap.Field {
	if len(keysAndValues) == 0 {
		return nil
	}

	fields := make([]zap.Field, 0, len(keysAndValues)/2)
	for i := 0; i < len(keysAndValues); i += 2 {
		key := keysAndValues[i].(string)
		fields = append(fields, zap.Any(key, keysAndValues[i+1]))
	}
	return fields
}
