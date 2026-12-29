// Package app 编排不依赖具体传输协议或中间件的应用。
package app

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/plugin"
)

type Options struct {
	AllowNoEntry           bool // 显式允许纯资源进程。辅助任务不算业务入口。
	ConfigPath             string
	HealthPolicies         map[string]HealthPolicy // 按插件 ID 配置，未指定的周期检查允许降级。
	PauseOnCriticalFailure bool
	HealthInterval         time.Duration // 0 仅做显式启动检查，降级失败时复查至恢复
	HealthTimeout          time.Duration // 单次检查时限，默认 3s
	StartupTimeout         time.Duration
	ShutdownTimeout        time.Duration
	StopReserve            time.Duration
	CloseReserve           time.Duration
	Observer               func(Event)
}

func (o *Options) defaults() error {
	if o.HealthInterval < 0 || o.HealthTimeout < 0 {
		return fmt.Errorf("%w: invalid health budgets", ErrConfig)
	}
	if o.HealthTimeout == 0 {
		o.HealthTimeout = 3 * time.Second
	}
	if o.StartupTimeout == 0 {
		o.StartupTimeout = 30 * time.Second
	}
	if o.ShutdownTimeout == 0 {
		o.ShutdownTimeout = 20 * time.Second
	}
	if o.StopReserve == 0 {
		o.StopReserve = o.ShutdownTimeout / 4
	}
	if o.CloseReserve == 0 {
		o.CloseReserve = o.ShutdownTimeout / 4
	}
	if o.StartupTimeout <= 0 || o.StopReserve <= 0 || o.CloseReserve <= 0 ||
		o.ShutdownTimeout <= 0 || o.ShutdownTimeout-o.CloseReserve <= o.StopReserve {
		return fmt.Errorf("%w: invalid startup/shutdown budgets", ErrConfig)
	}
	return nil
}

// Builder 由应用组合根串行使用。Build 后清单冻结。
type Builder struct {
	opts     Options
	defs     []registration
	sections []config.Section
	frozen   bool
}

type registration struct {
	plugin.Definition
	implementation func() plugin.Unit
}

func New(opts Options) *Builder { return &Builder{opts: opts} }

func (b *Builder) Section(factories ...func() config.Section) error {
	if b.frozen {
		return ErrState
	}
	var sections []config.Section
	if err := protect(func() error {
		check := config.NewRegistry().Register(b.sections...)
		for _, factory := range factories {
			section := factory()
			check.Register(section)
			sections = append(sections, section)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrDefinition, err)
	}
	b.sections = append(b.sections, sections...)
	return nil
}

// RemoveSection 显式移除已不再使用的配置。替换共享配置的某个消费者时，其余消费者仍可使用原配置。
func (b *Builder) RemoveSection(key string) error {
	if b.frozen {
		return ErrState
	}
	i := slices.IndexFunc(b.sections, func(s config.Section) bool {
		return strings.EqualFold(strings.TrimSpace(s.Key()), strings.TrimSpace(key))
	})
	if i < 0 {
		return fmt.Errorf("%w: unknown section %q", ErrDefinition, key)
	}
	b.sections = slices.Delete(b.sections, i, i+1)
	return nil
}

var validName = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)

func (b *Builder) index(id string) int {
	return slices.IndexFunc(b.defs, func(d registration) bool { return d.ID == id })
}

func (b *Builder) Use(defs ...plugin.Definition) error {
	if b.frozen {
		return ErrState
	}
	start := len(b.defs)
	for _, d := range defs {
		if !validName.MatchString(d.ID) || d.Decide == nil || b.index(d.ID) >= 0 {
			b.defs = b.defs[:start]
			return fmt.Errorf("%w: invalid or duplicate plugin %q", ErrDefinition, d.ID)
		}
		b.defs = append(b.defs, registration{Definition: d})
	}
	return nil
}

// Replace 在原位置整体替换定义。新定义独立声明配置角色、上下文和选择逻辑。
func (b *Builder) Replace(id string, d plugin.Definition) error {
	if b.frozen {
		return ErrState
	}
	i := b.index(id)
	if i < 0 || id != d.ID || d.Decide == nil {
		return fmt.Errorf("%w: cannot replace %q with %q", ErrDefinition, id, d.ID)
	}
	b.defs[i] = registration{Definition: d}
	return nil
}

// ReplaceImplementation 只替换正常启用分支的实例工厂。原定义负责选择、降级和全部装配契约。
func (b *Builder) ReplaceImplementation(id string, factory func() plugin.Unit) error {
	if b.frozen {
		return ErrState
	}
	i := b.index(id)
	if i < 0 || factory == nil {
		return fmt.Errorf("%w: cannot replace implementation of %q", ErrDefinition, id)
	}
	b.defs[i].implementation = factory
	return nil
}

func (b *Builder) Remove(id string) error {
	if b.frozen {
		return ErrState
	}
	i := b.index(id)
	if i < 0 {
		return fmt.Errorf("%w: unknown plugin %q", ErrDefinition, id)
	}
	b.defs = slices.Delete(b.defs, i, i+1)
	return nil
}

func (b *Builder) Build(ctx context.Context) (*Runtime, error) {
	if b.frozen {
		return nil, ErrState
	}
	b.frozen = true
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := b.opts.defaults(); err != nil {
		return nil, err
	}
	path := b.opts.ConfigPath
	var cfg config.Config
	if path != "" || len(b.sections) > 0 {
		if path == "" {
			path = config.ResolvePath()
		}
		err := protect(func() error {
			loaded, err := config.LoadConfig(path, config.NewRegistry().Register(b.sections...))
			if err == nil {
				cfg = *loaded
			}
			return err
		})
		if err != nil {
			return nil, &LifecycleError{ErrConfig, "load", "config", err}
		}
	}
	g, err := b.compile(ctx, &cfg)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.opts.HealthPolicies = maps.Clone(b.opts.HealthPolicies)
	return newRuntime(b.opts, g), nil
}

// 以裁剪后的清单为准，保留候选节点仅用于判断配置明确允许的条件跳过。
func (b *Builder) checkActivation(cfg *config.Config, candidates, selected map[string]*entry) error {
	owners := make(map[string][]*entry)
	for _, d := range b.defs {
		if e := candidates[d.ID]; e != nil {
			for _, key := range d.ActivationKeys {
				key = strings.ToLower(strings.TrimSpace(key))
				e.activationKeys = appendUnique(e.activationKeys, key)
			}
			for _, key := range e.activationKeys {
				owners[key] = append(owners[key], e)
			}
		}
	}
	for _, section := range b.sections {
		schema, ok := section.(interface {
			Roles(*config.Config) []plugin.Role
		})
		if !ok {
			continue
		}
		for _, role := range schema.Roles(cfg) {
			key := strings.ToLower(strings.TrimSpace(section.Key()) + "." + strings.TrimSpace(role.Switch))
			satisfied := false
			for _, e := range owners[key] {
				active := selected[e.id] != nil
				if role.SatisfiedBy(e.spec, active) {
					satisfied = true
					if active {
						e.activatedBy = appendUnique(e.activatedBy, key)
					}
				}
			}
			if !satisfied {
				return fmt.Errorf("%w: %s enabled without an active plugin (outputs=%v entry=%q)", ErrConfig, key, role.Provides, role.Entry)
			}
		}
	}
	return nil
}
