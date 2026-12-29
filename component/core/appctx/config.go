package appctx

import (
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

// DefaultTimezone 未配置 app.timezone 时的默认时区
const DefaultTimezone = "UTC"

// Config 表示服务名称、环境与时区配置
type Config struct {
	Name     string // Name 是服务名称
	Env      string // Env 是当前运行环境
	Version  string // Version 是当前版本号
	Timezone string // Timezone 是应用时区，默认 UTC
}

// Normalize 填充安全默认值
func (c *Config) Normalize() {
	if c == nil {
		return
	}
	c.Timezone = strings.TrimSpace(c.Timezone)
	if c.Timezone == "" || strings.EqualFold(c.Timezone, DefaultTimezone) {
		c.Timezone = DefaultTimezone
	}
}

// Validate 校验应用基础配置语义
func (c Config) Validate() error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name 不能为空")
	}
	tz := strings.TrimSpace(c.Timezone)
	if tz == "" {
		return errors.New("timezone 不能为空")
	}
	_, err := LoadTimezone(tz)
	return err
}
