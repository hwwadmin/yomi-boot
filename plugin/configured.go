package plugin

import "github.com/hwwadmin/yomi-boot/component/core/config"

// Configured 将单段配置映射为一次装配决定，后续阶段只捕获本次不可变配置。
func Configured[T any](id, section string, selectSpec func(*T) Spec) Definition {
	return Definition{ID: id, Section: section, Decide: func(c *config.Config) (Spec, error) {
		return selectSpec(config.MustSection[T](c, section)), nil
	}}
}
