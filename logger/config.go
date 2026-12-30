package logger

import (
	"strings"

	"github.com/hwwadmin/yomi-boot/errs"
	"github.com/hwwadmin/yomi-boot/traceid"
)

// LogType 文件日志类型
const (
	LogTypeAccess = "access"
	LogTypeInfo   = "info"
	LogTypeError  = "error"
	LogTypeDebug  = "debug"
)

// reservedFieldKeys 禁止出现在 log.fields 中的保留键
var reservedFieldKeys = map[string]struct{}{
	"time": {}, "level": {}, "log_type": {}, "service": {}, "env": {},
	"message": {}, "msg": {}, traceid.Traceparent: {},
	"caller": {}, "stack": {}, "name": {},
}

// RotationConfig 文件滚动与保留配置（须显式配置，无策略档）
type RotationConfig struct {
	MaxSizeMB     int   `mapstructure:"max_size_mb"`    // 单文件大小上限（MB）
	RetentionDays int   `mapstructure:"retention_days"` // 历史保留天数
	MaxBackups    int   `mapstructure:"max_backups"`    // 历史文件个数上限（按日志类型目录分别计，每类保留最新 N 个）
	MaxTotalMB    int   `mapstructure:"max_total_mb"`   // 整个 logs 根目录总容量上限（MB），统计含活跃日志文件；超出时从最旧历史开始删除
	Compress      *bool `mapstructure:"compress"`       // 历史是否 gzip；nil 默认 true
}

// CompressOrDefault 历史文件是否 gzip，默认 true
func (r RotationConfig) CompressOrDefault() bool {
	if r.Compress == nil {
		return true
	}
	return *r.Compress
}

// AccessConfig 文件 access 中间件配置（与 httprecord Kafka 审计无关）
type AccessConfig struct {
	Enabled       *bool    `mapstructure:"enabled"`         // nil 默认开启
	SkipPaths     []string `mapstructure:"skip_paths"`      // 不记录的精确路径
	MaxBodyBytes  int      `mapstructure:"max_body_bytes"`  // body 采集上限
	MaxFieldBytes int      `mapstructure:"max_field_bytes"` // 单字段（如 header 值）上限
	RecordBody    bool     `mapstructure:"record_body"`     // 是否采集 body
	ToConsole     bool     `mapstructure:"to_console"`      // access 是否同时打控制台
	SampleRate    float64  `mapstructure:"sample_rate"`     // 默认 1 全量；(0,1) 仅约束成功请求；>=400 必采
}

// EnabledOrDefault access 文件日志默认开启
func (c AccessConfig) EnabledOrDefault() bool {
	if c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

// SampleRateOrDefault 返回 access 采样率；未配/<=0/>1 均视为 1（全量）
func (c AccessConfig) SampleRateOrDefault() float64 {
	if c.SampleRate <= 0 || c.SampleRate > 1 {
		return 1
	}
	return c.SampleRate
}

// Config 表示日志输出配置
//
// 日志时间统一使用进程时区（启动时由 app.timezone 锁定，默认 UTC）；原 log.timezone 已移除。
type Config struct {
	Timezone       string            // 日志时间戳与文件轮转使用同一 IANA 时区
	Dir            string            // 日志根目录（其下 access/info/error/debug）
	Level          string            // 文件与控制台最低级别
	ConsoleEnabled *bool             // 是否输出控制台日志；nil 默认 true
	AsyncEnabled   *bool             // 是否异步写入；nil 默认 true，false 时退化为同步直写
	AsyncQueueSize int               // 异步队列容量（每输出目标条数）；0 默认 4096
	Fields         map[string]string // 静态标签，自动注入每条日志
	MaskSensitive  bool              // MaskSensitive 是否用注入的脱敏服务处理日志；false 时不调用脱敏组件（组件内聚判定）
	Rotation       RotationConfig    // 滚动与保留（必填）
	Access         AccessConfig      // 文件 access 中间件
}

// ConsoleEnabledOrDefault 是否输出控制台日志，未配置默认 true
func (c Config) ConsoleEnabledOrDefault() bool {
	if c.ConsoleEnabled == nil {
		return true
	}
	return *c.ConsoleEnabled
}

// AsyncEnabledOrDefault 是否异步写入，未配置默认 true
func (c Config) AsyncEnabledOrDefault() bool {
	if c.AsyncEnabled == nil {
		return true
	}
	return *c.AsyncEnabled
}

// Normalize 填充安全默认值并校验硬性约束
func (c *Config) Normalize() error {
	if c == nil {
		return errs.New("config 不能为 nil")
	}
	if strings.TrimSpace(c.Dir) == "" {
		c.Dir = "logs"
	}
	if strings.TrimSpace(c.Level) == "" {
		c.Level = "info"
	}
	if c.AsyncQueueSize < 0 {
		return errs.New("async_queue_size 不能为负数")
	}
	if c.AsyncQueueSize == 0 {
		c.AsyncQueueSize = defaultAsyncQueueSize
	}

	if c.Rotation.MaxSizeMB <= 0 || c.Rotation.RetentionDays <= 0 || c.Rotation.MaxBackups <= 0 {
		return errs.New("rotation.max_size_mb/retention_days/max_backups 必须显式配置且 > 0")
	}
	if c.Rotation.MaxTotalMB <= 0 {
		return errs.New("rotation.max_total_mb 必须显式配置且 > 0")
	}

	if err := validateFields(c.Fields); err != nil {
		return err
	}

	c.Access = c.Access.WithDefaults()
	return nil
}

// validateFields 校验 fields 不得覆盖系统保留键
// WithDefaults 返回补全正文限制、默认跳过路径和采样率的访问日志配置。
func (c AccessConfig) WithDefaults() AccessConfig {
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = 8192
	}
	if c.MaxFieldBytes <= 0 {
		c.MaxFieldBytes = 1024
	}
	if len(c.SkipPaths) == 0 {
		c.SkipPaths = []string{"/health", "/metrics", "/ready", "/live"}
	}
	// 默认全量；0 或越界归一为 1，避免「0=不采」歧义
	c.SampleRate = c.SampleRateOrDefault()
	return c
}

func validateFields(fields map[string]string) error {
	for k := range fields {
		key := strings.TrimSpace(k)
		if key == "" {
			return errs.New("fields 键不能为空")
		}
		if _, banned := reservedFieldKeys[key]; banned {
			return errs.Newf("fields 禁止覆盖保留键: %s", key)
		}
	}
	return nil
}
