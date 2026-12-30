package base

import (
	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/errs"
	"github.com/hwwadmin/yomi-boot/logger"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// LogSectionKey YAML 根 key
const LogSectionKey = "log"

// LogConfig 表示 log 配置段的 YAML 绑定
type LogConfig struct {
	Dir            string                `mapstructure:"dir"`              // 日志根目录（其下 access/info/error/debug）
	Level          string                `mapstructure:"level"`            // 文件与控制台最低级别
	ConsoleEnabled *bool                 `mapstructure:"console_enabled"`  // 是否输出控制台日志；nil 默认 true
	AsyncEnabled   *bool                 `mapstructure:"async_enabled"`    // 是否异步写入；nil 默认 true，false 时同步直写
	AsyncQueueSize int                   `mapstructure:"async_queue_size"` // 异步队列容量（每输出目标条数）；0 默认 4096
	Fields         map[string]string     `mapstructure:"fields"`           // 静态标签，自动注入每条日志
	MaskSensitive  *bool                 `mapstructure:"mask_sensitive"`   // 日志是否经统一脱敏服务；nil 默认 true，规则见 masking 段
	Rotation       logger.RotationConfig `mapstructure:"rotation"`         // 滚动与保留（必填）
	Access         logger.AccessConfig   `mapstructure:"access"`           // 文件 access 中间件
}

// MaskSensitiveOrDefault 日志是否脱敏，未配置默认 true
func (c LogConfig) MaskSensitiveOrDefault() bool {
	if c.MaskSensitive == nil {
		return true
	}
	return *c.MaskSensitive
}

// ToConfig 映射日志配置，默认值和校验由 logger.Config.Normalize 统一处理。
func (c LogConfig) ToConfig() logger.Config {
	return logger.Config{
		Dir:            c.Dir,
		Level:          c.Level,
		ConsoleEnabled: c.ConsoleEnabled,
		AsyncEnabled:   c.AsyncEnabled,
		AsyncQueueSize: c.AsyncQueueSize,
		Fields:         c.Fields,
		MaskSensitive:  c.MaskSensitiveOrDefault(),
		Rotation:       c.Rotation,
		Access:         c.Access,
	}
}

// Validate 校验 log 配置段语义
func (c LogConfig) Validate() error {
	cfg := c.ToConfig()
	if err := cfg.Normalize(); err != nil {
		return errs.Wrap(err, "%s", LogSectionKey)
	}
	return nil
}

// LogSection 只注册日志配置。HTTP 应用使用 HTTPLogSection 绑定访问日志层。
func LogSection() config.Section {
	return config.NewSection(LogSectionKey, new(LogConfig), func(c *LogConfig, _ *config.Config) error {
		if config.BoolOr(c.Access.Enabled, false) {
			return errs.New("log.access.enabled 需要通过 HTTPLogSection 注册访问日志中间件契约")
		}
		return c.Validate()
	})
}

// HTTPLogSection 要求开启访问日志的插件向指定集合贡献中间件。
func HTTPLogSection[T any](layers capability.Group[T]) func() config.Section {
	return func() config.Section {
		return plugin.SettingsFor(LogSectionKey, func(c LogConfig) []plugin.Role {
			if !c.Access.EnabledOrDefault() {
				return nil
			}
			return []plugin.Role{{Switch: "access.enabled", Provides: []capability.Port{layers.Port()}}}
		})
	}
}
