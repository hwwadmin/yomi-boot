package base

import (
	"github.com/hwwadmin/yomi-boot/appctx"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/errs"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// AppSectionKey YAML 根 key
const AppSectionKey = "app"

// AppConfig 表示 app 配置段的 YAML 绑定
type AppConfig struct {
	Name     string `mapstructure:"name"`     // Name 是服务名称
	Env      string `mapstructure:"env"`      // Env 是当前运行环境
	Version  string `mapstructure:"version"`  // Version 是当前版本号
	Timezone string `mapstructure:"timezone"` // Timezone 是应用时区，默认 UTC
}

// ToConfig 转换为运行时配置并填充默认值
func (c AppConfig) ToConfig() appctx.Config {
	cfg := appctx.Config{
		Name:     c.Name,
		Env:      c.Env,
		Version:  c.Version,
		Timezone: c.Timezone,
	}
	cfg.Normalize()
	return cfg
}

// Validate 校验 app 配置段语义
func (c AppConfig) Validate() error {
	if err := c.ToConfig().Validate(); err != nil {
		return errs.Wrap(err, "%s", AppSectionKey)
	}
	return nil
}

// AppSection 返回 app 配置段
func AppSection() config.Section {
	return plugin.Settings[AppConfig](AppSectionKey)
}
