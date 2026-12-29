package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

// Section 一段可注册配置
type Section interface {
	Key() string                // Key 返回 YAML 根 key，须全局唯一
	Target() any                // Target 返回供 UnmarshalKey 写入的指针
	Validate(cfg *Config) error // Validate 校验本段语义
}

// Registry 配置段注册表
type Registry struct {
	loadMu   sync.Mutex
	defaults []reflect.Value
	sections []Section
	index    map[string]Section
}

// NewRegistry 创建空注册表
func NewRegistry() *Registry {
	return &Registry{
		index: make(map[string]Section),
	}
}

// sectionKey 与 Viper 的大小写不敏感查找规则保持一致。Keys 仍返回注册时的原名。
func sectionKey(key string) string {
	return strings.ToLower(strings.TrimSpace(key))
}

// Register 注册配置段；key 为空或重复时 panic（Fail Fast）
func (r *Registry) Register(sections ...Section) *Registry {
	if r == nil {
		panic(errors.New("配置注册表不能为空"))
	}
	if r.index == nil {
		r.index = make(map[string]Section)
	}
	for _, s := range sections {
		if s == nil {
			panic(errors.New("配置段不能为空"))
		}
		key := sectionKey(s.Key())
		if key == "" {
			panic(errors.New("配置段 key 不能为空"))
		}
		if previous, exists := r.index[key]; exists {
			panic(errors.Newf("配置段 key 重复注册: %s 与 %s", previous.Key(), s.Key()))
		}
		target := reflect.ValueOf(s.Target())
		if !target.IsValid() || target.Kind() != reflect.Pointer || target.IsNil() {
			panic(errors.Newf("配置段 target 应为非空指针: %s", key))
		}
		r.defaults = append(r.defaults, cloneSetting(target))
		r.sections = append(r.sections, s)
		r.index[key] = s
	}
	return r
}

// Keys 返回已注册根 key（注册顺序）
func (r *Registry) Keys() []string {
	if r == nil {
		return nil
	}
	keys := make([]string, 0, len(r.sections))
	for _, s := range r.sections {
		keys = append(keys, s.Key())
	}
	return keys
}

// Has 判断是否已注册指定根 key
func (r *Registry) Has(key string) bool {
	if r == nil || r.index == nil {
		return false
	}
	_, ok := r.index[sectionKey(key)]
	return ok
}

// Config 已绑定的配置
type Config struct {
	supplied map[string]bool // 键存在表示用户提供了该路径，值为布尔开关的解析结果。
	sections map[string]any
	order    []string
}

// Supplied 只报告实际出现在文件中的根段或叶子字段路径，区别于注册时注入的默认值。
func (c *Config) Supplied(key string) bool {
	if c == nil {
		return false
	}
	_, ok := c.supplied[sectionKey(key)]
	return ok
}

// ExplicitlyEnabled 只检查文件中明确打开的布尔开关，不使用注册默认值。
func (c *Config) ExplicitlyEnabled(key string) bool { return c != nil && c.supplied[sectionKey(key)] }

// Has 判断配置是否包含指定根 key
func (c *Config) Has(key string) bool {
	if c == nil || c.sections == nil {
		return false
	}
	_, ok := c.sections[sectionKey(key)]
	return ok
}

// Keys 返回已绑定的根 key（注册顺序）
func (c *Config) Keys() []string {
	if c == nil {
		return nil
	}
	out := make([]string, len(c.order))
	copy(out, c.order)
	return out
}

// MustSection 按 key 取出已绑定的强类型配置指针；缺失或类型不匹配时 panic
func MustSection[T any](c *Config, key string) *T {
	if c == nil || c.sections == nil {
		panic(errors.New("配置不能为空"))
	}
	normalized := sectionKey(key)
	s, ok := c.sections[normalized]
	if !ok {
		panic(errors.Newf("配置段不存在: %s", normalized))
	}
	typed, ok := s.(*T)
	if !ok || typed == nil {
		panic(errors.Newf("配置段类型不匹配: %s", normalized))
	}
	return typed
}

// typedSection 泛型配置段实现
type typedSection[T any] struct {
	switches []string
	key      string
	target   *T
	validate func(*T, *Config) error
}

// NewSection 创建配置段。switches 为本段中需要插件承接的布尔开关相对路径。
func NewSection[T any](key string, target *T, validate func(*T, *Config) error, switches ...string) Section {
	if target == nil {
		panic(errors.Newf("配置段 target 不能为空: %s", key))
	}
	return &typedSection[T]{
		switches: slices.Clone(switches),
		key:      strings.TrimSpace(key),
		target:   target,
		validate: validate,
	}
}

// Switches 即使没有任何插件注册也能列出当前配置段的角色开关。
func (s *typedSection[T]) Switches() []string { return slices.Clone(s.switches) }

// Key 返回配置段根 key
func (s *typedSection[T]) Key() string {
	return s.key
}

// Target 返回供 UnmarshalKey 写入的指针
func (s *typedSection[T]) Target() any {
	return s.target
}

// Validate 校验本段语义
func (s *typedSection[T]) Validate(cfg *Config) error {
	if s.validate == nil {
		return nil
	}
	return s.validate(s.target, cfg)
}

// validateCandidate 使用本轮配置段，校验函数可以通过 cfg 读取其他段的候选值。
func (s *typedSection[T]) validateCandidate(cfg *Config) error {
	candidate := *s
	candidate.target = MustSection[T](cfg, s.key)
	return candidate.Validate(cfg)
}

// formatUnknownRootKeys 格式化未注册根 key 错误信息
func formatUnknownRootKeys(keys []string) string {
	return fmt.Sprintf("配置存在未注册段: %s", strings.Join(keys, ", "))
}
