package base

import (
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/errs"
	"github.com/hwwadmin/yomi-boot/masking"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// MaskingSectionKey YAML 根 key
const MaskingSectionKey = "masking"

// RuleBootConfig 单条脱敏规则的 YAML 绑定
type RuleBootConfig struct {
	Keys     []string `mapstructure:"keys"`      // 敏感字段名集合（大小写不敏感，按 match 匹配）
	Strategy string   `mapstructure:"strategy"`  // 策略名：redact / keep_edges / 内置或已注册策略
	KeepHead int      `mapstructure:"keep_head"` // 仅 keep_edges：保留前缀字符数（rune 计）
	KeepTail int      `mapstructure:"keep_tail"` // 仅 keep_edges：保留后缀字符数（rune 计）
}

// MaskingConfig masking 配置段的 YAML 绑定
type MaskingConfig struct {
	Placeholder string           `mapstructure:"placeholder"` // redact 占位符，默认 ***
	Match       string           `mapstructure:"match"`       // contains（默认）/ exact
	Rules       []RuleBootConfig `mapstructure:"rules"`       // 按序首条命中生效；空=不脱敏（引擎零内置规则）
}

// ToConfig 转换为运行时配置
func (c MaskingConfig) ToConfig() masking.Config {
	rules := make([]masking.RuleConfig, 0, len(c.Rules))
	for _, rule := range c.Rules {
		rules = append(rules, masking.RuleConfig{
			Keys:     rule.Keys,
			Strategy: rule.Strategy,
			KeepHead: rule.KeepHead,
			KeepTail: rule.KeepTail,
		})
	}
	return masking.Config{
		Placeholder: c.Placeholder,
		Match:       c.Match,
		Rules:       rules,
	}
}

// Validate 校验 masking 配置段语义（含策略名是否已注册）
func (c MaskingConfig) Validate() error {
	if _, err := masking.New(c.ToConfig()); err != nil {
		return errs.Wrap(err, "%s", MaskingSectionKey)
	}
	return nil
}

// MaskingSection 返回 masking 配置段
func MaskingSection() config.Section {
	return plugin.Settings[MaskingConfig](MaskingSectionKey)
}
