package plugin

import "github.com/hwwadmin/yomi-boot/component/core/config"

// Configured 将单段配置映射为一次装配决定，后续阶段只捕获本次不可变配置。
func Configured[T any](id, section string, selectSpec func(*T) Spec) Definition {
	return Definition{ID: id, Sections: []string{section}, ActivationKeys: []string{section + ".enabled"}, Decide: func(c *config.Config) (Spec, error) {
		return selectSpec(config.MustSection[T](c, section)), nil
	}}
}

// ActivatedBy 使用完整配置路径指定显式启用键。共享段的派生插件可传空，表示不拥有开关。
func (d Definition) ActivatedBy(keys ...string) Definition {
	d.ActivationKeys = append([]string{}, keys...)
	return d
}
