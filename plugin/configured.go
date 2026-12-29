package plugin

import (
	"slices"

	"github.com/hwwadmin/yomi-boot/component/core/config"
)

// Role 描述开启开关后，承接该角色的同一个插件需要提供的能力和入口。
type Role struct {
	Switch        string // 相对于配置段的布尔路径
	Provides      []Port
	Entry         EntryKind
	DefaultOn     bool   // 未配置开关时是否要求该角色。
	SkipIfMissing []Port // 仅允许已声明入口在这些候选能力全部缺席时被裁剪。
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
	roles func() []Role
}

// Settings 注册配置值、校验器和角色。即使清单裁剪了插件，仍能按配置检查角色。
func Settings[T interface{ Validate() error }](key string, roles ...Role) config.Section {
	fixed := cloneRoles(roles)
	return SettingsFor(key, func(T) []Role { return fixed })
}

// SettingsFor 根据本次已校验的配置确定角色。回调只读配置，不访问运行期资源。
func SettingsFor[T interface{ Validate() error }](key string, roles func(T) []Role) config.Section {
	target := new(T)
	section := config.NewSection(key, target, func(c *T, _ *config.Config) error { return (*c).Validate() })
	return &settings[T]{section, func() []Role { return roles(*target) }}
}

func (s *settings[T]) Roles() []Role { return cloneRoles(s.roles()) }

func cloneRoles(roles []Role) []Role {
	out := slices.Clone(roles)
	for i := range out {
		out[i].Provides = slices.Clone(out[i].Provides)
		out[i].SkipIfMissing = slices.Clone(out[i].SkipIfMissing)
	}
	return out
}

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
