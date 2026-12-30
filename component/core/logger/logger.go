package logger

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/masking"
)

// Logger 管理各级日志的输出、异步队列及文件生命周期。
type Logger struct {
	closeOnce sync.Once
	closeErr  error
	files     map[Level]slog.Handler
	console   slog.Handler
	location  *time.Location
	maskSvc   *masking.Service
	rotators  []*FileRotator // rotators 是全部文件滚动器，停机时 flush 后 sync+close
	sinks     []*asyncSink   // sinks 是全部异步 sink，停机时统一 flush/stop
	cfg       Config
}

var defaultHub atomic.Pointer[Logger]

// Flush 将各异步 sink 中在途日志落盘；timeout 为总预算，
// 单个 sink 超时返回错误但不影响其余 sink。异步关闭时为无操作。
func Flush(timeout time.Duration) error {
	hub := defaultHub.Load()
	if hub == nil {
		return nil
	}
	return hub.Flush(timeout)
}

// Flush 按总预算逐个刷新 sink；超时的 sink 记入错误
func (h *Logger) Flush(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = defaultFlushTimeout
	}
	deadline := time.Now().Add(timeout)
	var errs []error
	for _, s := range h.sinks {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			errs = append(errs, errors.Newf("logger: sink[%s] flush 预算耗尽", s.name))
			continue
		}
		if err := s.Flush(remaining); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Sync 将缓冲日志刷入各输出目标，应在进程退出前调用（通常配合 defer）
func Sync() error {
	hub := defaultHub.Load()
	if hub == nil {
		return nil
	}
	return hub.sync()
}

func (hub *Logger) sync() error {
	flushErr := hub.Flush(defaultFlushTimeout)
	var errs []error
	for _, r := range hub.rotators {
		if err := ignoreSyncError(r.Sync()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(append([]error{flushErr}, errs...)...)
}

// InitLogger 为直接使用组件的进程设置默认日志。应用运行时使用独立的 New 实例。
func InitLogger(serviceName, env string, cfg Config, mask *masking.Service) (func() error, error) {
	l, err := New(serviceName, env, cfg, mask)
	if err != nil {
		return nil, err
	}
	defaultHub.Store(l)
	return l.Close, nil
}

// New 创建独立日志输出，调用方拥有关闭责任。
func New(serviceName, env string, logCfg Config, maskSvc *masking.Service) (*Logger, error) {
	if err := logCfg.Normalize(); err != nil {
		return nil, errors.Wrap(err, "日志配置校验失败")
	}
	// 脱敏开关内聚在组件：关闭时不持有脱敏服务，日志全部原文直出
	if !logCfg.MaskSensitive {
		maskSvc = nil
	}

	return newLogHub(serviceName, env, logCfg, maskSvc)
}

type contextKey struct{}

func (hub *Logger) BindContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, contextKey{}, hub)
}

func fromContext(ctx context.Context) *Logger {
	if ctx != nil {
		if hub, ok := ctx.Value(contextKey{}).(*Logger); ok {
			return hub
		}
	}
	return defaultHub.Load()
}

func (hub *Logger) Close() error {
	hub.closeOnce.Do(func() {
		defaultHub.CompareAndSwap(hub, nil)
		syncErr := hub.sync()
		var closeErrs []error
		for _, s := range hub.sinks {
			s.Stop()
		}
		for _, r := range hub.rotators {
			if err := r.Close(); err != nil {
				closeErrs = append(closeErrs, err)
			}
		}
		hub.closeErr = errors.Join(append([]error{syncErr}, closeErrs...)...)
	})
	return hub.closeErr
}

// newLogHub 构建控制台 + 四文件分流的日志枢纽
func newLogHub(serviceName, env string, cfg Config, maskSvc *masking.Service) (*Logger, error) {
	location := time.Local
	if cfg.Timezone != "" {
		loc, err := time.LoadLocation(cfg.Timezone)
		if err != nil {
			return nil, err
		}
		location = loc
	}
	minLevel := parseLevel(cfg.Level, slog.LevelInfo)
	hub := &Logger{cfg: cfg, maskSvc: maskSvc, files: make(map[Level]slog.Handler), location: location}
	writer := func(name string, w io.Writer) io.Writer {
		if cfg.AsyncEnabledOrDefault() {
			return hub.addSink(name, w, cfg.AsyncQueueSize)
		}
		return w
	}
	attrs := []slog.Attr{slog.String("service", serviceName), slog.String("env", env)}
	for k, v := range cfg.Fields {
		if k, v = strings.TrimSpace(k), strings.TrimSpace(v); k != "" && v != "" {
			attrs = append(attrs, slog.String(k, v))
		}
	}
	if cfg.ConsoleEnabledOrDefault() {
		hub.console = newConsoleHandler(writer("console", &consoleWriter{w: os.Stdout}), minLevel).WithAttrs(attrs)
	}
	makeRot := func(logType string) (*FileRotator, error) {
		return NewFileRotator(RotatorOptions{
			RootDir:       cfg.Dir,
			Timezone:      cfg.Timezone,
			LogType:       logType,
			MaxSizeMB:     cfg.Rotation.MaxSizeMB,
			RetentionDays: cfg.Rotation.RetentionDays,
			MaxBackups:    cfg.Rotation.MaxBackups,
			MaxTotalMB:    cfg.Rotation.MaxTotalMB,
			Compress:      cfg.Rotation.CompressOrDefault(),
		})
	}

	for _, level := range []Level{LevelAccess, LevelInfo, LevelError, LevelDebug} {
		if level == LevelDebug && minLevel > slog.LevelDebug {
			continue
		}
		name := string(level)
		rot, err := makeRot(name)
		if err != nil {
			hub.abort()
			return nil, errors.Wrap(err, "初始化 %s 日志失败", name)
		}
		hub.rotators = append(hub.rotators, rot)
		threshold := minLevel
		if level == LevelAccess {
			threshold = slog.LevelInfo
		}
		h := slog.NewJSONHandler(writer(name, rot), &slog.HandlerOptions{
			Level: threshold, AddSource: true, ReplaceAttr: logAttribute,
		}).WithAttrs([]slog.Attr{slog.String("log_type", name)}).WithAttrs(attrs)
		hub.files[level] = h
	}
	hub.files[LevelWarn] = hub.files[LevelInfo]
	return hub, nil
}

// addSink 为目标创建异步 sink 并登记，供 flush/stop 统一管理
func (h *Logger) addSink(name string, dst io.Writer, queueSize int) io.Writer {
	sink := newAsyncSink(name, dst, queueSize)
	h.sinks = append(h.sinks, sink)
	return sink
}

// abort 构建失败路径：停止已创建的 sink 并关闭已创建的滚动器
func (h *Logger) abort() {
	for _, s := range h.sinks {
		s.Stop()
	}
	for _, r := range h.rotators {
		_ = r.Close()
	}
}

// parseLevel 将级别字符串解析为 slog.Level，无法识别时返回 defaultLevel
func parseLevel(levelText string, defaultLevel slog.Level) slog.Level {
	switch strings.ToLower(strings.TrimSpace(levelText)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return defaultLevel
	}
}

// consoleWriter 控制台 Writer 包装，便于统一错误包装
type consoleWriter struct {
	w io.Writer
}

// Write 写入控制台
func (c *consoleWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if err != nil {
		return n, errors.Wrap(err, "写入控制台日志失败")
	}
	return n, nil
}

// ignoreSyncError 忽略 stdout/stderr 上常见的 sync 无效参数错误
func ignoreSyncError(err error) error {
	if err == nil {
		return nil
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) &&
		(pathErr.Path == "stdout" || pathErr.Path == "stderr" || pathErr.Path == "/dev/stdout" || pathErr.Path == "/dev/stderr") {
		return nil
	}
	return errors.Wrap(err, "刷新日志缓冲失败")
}

// CurrentAccessConfig 返回当前 access 配置副本（未初始化时返回零值，EnabledOrDefault 仍为 true）
func CurrentAccessConfig() AccessConfig {
	hub := defaultHub.Load()
	if hub == nil {
		return AccessConfig{}
	}
	return hub.cfg.Access
}

// Masking 返回当前上下文的日志脱敏服务。
func Masking(ctx context.Context) *masking.Service {
	if b, ok := bindingFrom(ctx); ok {
		return b.Masking
	}
	hub := fromContext(ctx)
	if hub == nil {
		return nil
	}
	return hub.maskSvc
}

// MaskQuery 用当前日志脱敏服务处理 query string，与 access 日志同一套服务。
// 未初始化或未开启脱敏时原样返回。
func MaskQuery(raw string) string {
	return Masking(context.Background()).MaskQuery(raw)
}
