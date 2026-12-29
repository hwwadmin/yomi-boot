package loggerplugin

import (
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// SectionKey YAML 根 key
const SectionKey = "log"

// RotationBootConfig 文件滚动与保留配置的 YAML 绑定
type RotationBootConfig struct {
	MaxSizeMB     int   `mapstructure:"max_size_mb"`    // 单文件大小上限（MB）
	RetentionDays int   `mapstructure:"retention_days"` // 历史保留天数
	MaxBackups    int   `mapstructure:"max_backups"`    // 历史文件个数上限（按日志类型目录分别计，每类保留最新 N 个）
	MaxTotalMB    int   `mapstructure:"max_total_mb"`   // 整个 logs 根目录总容量上限（MB），统计含活跃日志文件；超出时从最旧历史开始删除
	Compress      *bool `mapstructure:"compress"`       // 历史是否 gzip；nil 默认 true
}

// AccessBootConfig 文件 access 中间件配置的 YAML 绑定
type AccessBootConfig struct {
	Enabled       *bool    `mapstructure:"enabled"`         // nil 默认开启
	SkipPaths     []string `mapstructure:"skip_paths"`      // 不记录的精确路径
	MaxBodyBytes  int      `mapstructure:"max_body_bytes"`  // body 采集上限
	MaxFieldBytes int      `mapstructure:"max_field_bytes"` // 单字段（如 header 值）上限
	RecordBody    bool     `mapstructure:"record_body"`     // 是否采集 body
	ToConsole     bool     `mapstructure:"to_console"`      // access 是否同时打控制台
	SampleRate    float64  `mapstructure:"sample_rate"`     // 默认 1 全量；(0,1) 仅约束成功请求；>=400 必采
}

// BootConfig 表示 log 配置段的 YAML 绑定
type BootConfig struct {
	Dir            string             `mapstructure:"dir"`              // 日志根目录（其下 access/info/error/debug）
	Level          string             `mapstructure:"level"`            // 文件与控制台最低级别
	ConsoleEnabled *bool              `mapstructure:"console_enabled"`  // 是否输出控制台日志；nil 默认 true
	AsyncEnabled   *bool              `mapstructure:"async_enabled"`    // 是否异步写入；nil 默认 true，false 时同步直写
	AsyncQueueSize int                `mapstructure:"async_queue_size"` // 异步队列容量（每输出目标条数）；0 默认 4096
	Fields         map[string]string  `mapstructure:"fields"`           // 静态标签，自动注入每条日志
	MaskSensitive  *bool              `mapstructure:"mask_sensitive"`   // 日志是否经统一脱敏服务；nil 默认 true，规则见 masking 段
	Rotation       RotationBootConfig `mapstructure:"rotation"`         // 滚动与保留（必填）
	Access         AccessBootConfig   `mapstructure:"access"`           // 文件 access 中间件
}

// MaskSensitiveOrDefault 日志是否脱敏，未配置默认 true
func (c BootConfig) MaskSensitiveOrDefault() bool {
	if c.MaskSensitive == nil {
		return true
	}
	return *c.MaskSensitive
}

// ToConfig 转换为运行时配置并填充默认值
func (c BootConfig) ToConfig() logger.Config {
	cfg := logger.Config{
		Dir:            c.Dir,
		Level:          c.Level,
		ConsoleEnabled: c.ConsoleEnabled,
		AsyncEnabled:   c.AsyncEnabled,
		AsyncQueueSize: c.AsyncQueueSize,
		Fields:         c.Fields,
		MaskSensitive:  c.MaskSensitiveOrDefault(),
		Rotation: logger.RotationConfig{
			MaxSizeMB:     c.Rotation.MaxSizeMB,
			RetentionDays: c.Rotation.RetentionDays,
			MaxBackups:    c.Rotation.MaxBackups,
			MaxTotalMB:    c.Rotation.MaxTotalMB,
			Compress:      c.Rotation.Compress,
		},
		Access: logger.AccessConfig{
			Enabled:       c.Access.Enabled,
			SkipPaths:     c.Access.SkipPaths,
			MaxBodyBytes:  c.Access.MaxBodyBytes,
			MaxFieldBytes: c.Access.MaxFieldBytes,
			RecordBody:    c.Access.RecordBody,
			ToConsole:     c.Access.ToConsole,
			SampleRate:    c.Access.SampleRate,
		},
	}
	_ = cfg.Normalize()
	return cfg
}

// Validate 校验 log 配置段语义
func (c BootConfig) Validate() error {
	cfg := c.ToConfig()
	if err := cfg.Normalize(); err != nil {
		return errors.Wrap(err, "%s", SectionKey)
	}
	return nil
}

// ConfigSection 只注册日志配置。HTTP 应用使用 HTTPConfigSection 绑定访问日志层。
func ConfigSection() config.Section {
	return config.NewSection(SectionKey, new(BootConfig), func(c *BootConfig, _ *config.Config) error {
		if config.BoolOr(c.Access.Enabled, false) {
			return errors.New("log.access.enabled 需要通过 HTTPConfigSection 注册访问日志中间件契约")
		}
		return c.Validate()
	})
}

// HTTPConfigSection 要求开启访问日志的插件向指定集合贡献中间件。
func HTTPConfigSection[T any](layers plugin.Group[T]) func() config.Section {
	return func() config.Section {
		return plugin.SettingsFor(SectionKey, func(c BootConfig) []plugin.Role {
			if !c.ToConfig().Access.EnabledOrDefault() {
				return nil
			}
			return []plugin.Role{{Switch: "access.enabled", Provides: []plugin.Port{layers.Port()}}}
		})
	}
}
