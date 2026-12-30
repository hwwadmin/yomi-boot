package plugin

import (
	"slices"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/config"
)

// Role 是当前配置要求的角色，承接它的同一个插件必须满足所有输出和入口约束。
type Role struct {
	Switch        string // 相对于配置段的布尔路径
	Provides      []capability.Port
	Entry         EntryKind
	SkipIfMissing []capability.Port // 仅允许已声明入口在这些候选能力全部缺席时被裁剪。
}

// SatisfiedBy 只允许同一节点承接本角色的全部输出，类型和名称必须同时匹配。
func (r Role) SatisfiedBy(spec Spec, selected bool) bool {
	if !spec.Enabled || spec.Fallback || r.Entry != "" && spec.Entry != r.Entry {
		return false
	}
	for _, port := range r.Provides {
		if !slices.Contains(spec.Provides, port) {
			return false
		}
	}
	if selected {
		return true
	}
	// 仅当条件入口因全部备选能力缺席而被裁剪时，允许跳过可选角色。
	if len(r.SkipIfMissing) == 0 {
		return false
	}
	for _, port := range r.SkipIfMissing {
		if !slices.Contains(spec.RunIfAvailable, port) {
			return false
		}
	}
	return true
}

type settings[T any] struct {
	*config.TypedSection[T]
	roles func(T) []Role
}

// Settings 使用默认的 enabled 开关。显式开启时必须有对应的活动插件。
func Settings[T interface{ Validate() error }](key string) config.Section {
	return SettingsFor[T](key, nil)
}

// SettingsFor 使用类型化配置决定需要哪些角色。回调只返回当前生效的角色。
func SettingsFor[T interface{ Validate() error }](key string, roles func(T) []Role) config.Section {
	section := config.NewSection(key, new(T), func(c *T, _ *config.Config) error { return (*c).Validate() })
	return &settings[T]{TypedSection: section, roles: roles}
}

func (s *settings[T]) Roles(cfg *config.Config) []Role {
	if s.roles != nil {
		return s.roles(*config.MustSection[T](cfg, s.Key()))
	}
	if cfg.ExplicitlyEnabled(s.Key() + ".enabled") {
		return []Role{{Switch: "enabled"}}
	}
	return nil
}

// Configured 将单段配置映射为一次装配决定，后续阶段只捕获本次不可变配置。
func Configured[T any](id, section string, selectSpec func(*T) Spec) Definition {
	return Definition{ID: id, Sections: []string{section}, ActivationKeys: []string{section + ".enabled"}, Decide: func(c *config.Config) (Spec, error) {
		return selectSpec(config.MustSection[T](c, section)), nil
	}}
}

// ActivatedBy 声明本定义可承接的配置角色，不改变 Decide 的启用条件。传空清除声明。
func (d Definition) ActivatedBy(keys ...string) Definition {
	d.ActivationKeys = append([]string{}, keys...)
	return d
}

// ConfiguredIfPresent 允许移除共享配置段。依赖该配置的可选中间件会一并停用。
func ConfiguredIfPresent[T any](id, key string, selectSpec func(*T) Spec) Definition {
	return Definition{ID: id, Sections: []string{key}, Decide: func(c *config.Config) (Spec, error) {
		if !c.Has(key) {
			return Disabled(key + " section removed"), nil
		}
		return selectSpec(config.MustSection[T](c, key)), nil
	}}
}
