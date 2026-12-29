package redisratelimitplugin

import (
	"github.com/hwwadmin/yomi-boot/component/common/redisratelimit"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ratelimit"
)

// SectionKey YAML 根 key
const SectionKey = "ratelimit"

// BootConfig 表示 ratelimit 配置段的 YAML 绑定。
// Redis 故障策略不在配置段里，由调用方每次传入的 Rule 决定，空白默认 fail_closed。
type BootConfig struct {
	Enabled   *bool  `mapstructure:"enabled"`    // Enabled 是否启用限流组件，未配置默认 false
	KeyPrefix string `mapstructure:"key_prefix"` // KeyPrefix 是 Redis 限流 Key 前缀
}

// EnabledOrDefault 返回是否启用限流，未配置默认 false
func (c BootConfig) EnabledOrDefault() bool {
	return c.Enabled != nil && *c.Enabled
}

// ToConfig 转换为运行时配置
func (c BootConfig) ToConfig() redisratelimit.Config {
	return redisratelimit.Config{
		KeyPrefix: c.KeyPrefix,
	}
}

// Validate 校验 ratelimit 配置段语义（仅 enabled=true 时校验）
func (c BootConfig) Validate() error {
	if !c.EnabledOrDefault() {
		return nil
	}
	if err := c.ToConfig().Validate(); err != nil {
		return errors.Wrap(err, "%s", SectionKey)
	}
	return nil
}

// ConfigSection 返回 ratelimit 配置段
func ConfigSection() config.Section {
	return plugin.SettingsFor(SectionKey, func(c BootConfig) []plugin.Role {
		if !c.EnabledOrDefault() {
			return nil
		}
		return []plugin.Role{{Switch: "enabled", Provides: []plugin.Port{ratelimit.Limit.Port(), ratelimit.Enforced.Port()}}}
	})
}
