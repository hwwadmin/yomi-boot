package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// Plan 不携带工厂、配置或运行期资源。CloseOrder 是满足依赖的参考顺序，无关分支可并行关闭。
type Plan struct {
	Providers    map[string]string
	Contributors map[string][]string
	CloseOrder   []string
	Budget       Budget
	Steps        []Step
	Skipped      []Skip
}
type Budget struct {
	StartupTimeout  time.Duration
	ShutdownTimeout time.Duration
	StopReserve     time.Duration
	CloseReserve    time.Duration
	MaxIntakeBlock  time.Duration
}

func (o Options) budget() Budget {
	// 领取从停止信号开始退出。为服务端唤醒、网络往返和收尾预留时间。
	return Budget{
		StartupTimeout:  o.StartupTimeout,
		ShutdownTimeout: o.ShutdownTimeout,
		StopReserve:     o.StopReserve,
		CloseReserve:    o.CloseReserve,
		MaxIntakeBlock:  max(time.Nanosecond, (o.ShutdownTimeout-o.CloseReserve)/3),
	}
}

// Edge 区分能力依赖和顺序约束。同一提供者可以满足多个输入。
type Edge struct {
	Provider   string
	Kind       string
	Capability string
}

type Step struct {
	Constraints []plugin.Constraint
	Fallback    bool
	Entry       plugin.EntryKind
	Edges       []Edge
	ID          string
	DependsOn   []string
	CloseBefore []string
	Provides    []string
	Requires    []string
	Optional    []string
}
type Skip struct{ ID, Reason string }

type entry struct {
	id          string
	spec        plugin.Spec
	deps        []*entry
	edges       []Edge
	resources   []*entry
	releaseDeps []*entry
	bindings    []plugin.Port
}

type graph struct {
	order        []*entry
	releaseOrder []*entry
	skipped      []Skip
}

func (g graph) plan(opts Options) Plan {
	p := Plan{
		Skipped:      slices.Clone(g.skipped),
		Providers:    make(map[string]string),
		Contributors: make(map[string][]string),
		Budget:       opts.budget(),
	}
	for _, e := range g.releaseOrder {
		p.CloseOrder = append(p.CloseOrder, e.id)
	}
	for _, e := range g.order {
		s := Step{ID: e.id, Constraints: slices.Clone(e.spec.Constraints), Fallback: e.spec.Fallback, Entry: e.spec.Entry, Edges: slices.Clone(e.edges)}
		for _, d := range e.deps {
			s.DependsOn = append(s.DependsOn, d.id)
		}
		for _, d := range e.releaseDeps {
			s.CloseBefore = append(s.CloseBefore, d.id)
		}
		for _, k := range e.spec.Provides {
			s.Provides = append(s.Provides, k.Name())
			if k.Grouped() {
				p.Contributors[k.Name()] = append(p.Contributors[k.Name()], e.id)
			} else {
				p.Providers[k.Name()] = e.id
			}
		}
		for _, k := range e.spec.Requires {
			s.Requires = append(s.Requires, k.Name())
		}
		for _, k := range e.spec.Optional {
			s.Optional = append(s.Optional, k.Name())
		}
		p.Steps = append(p.Steps, s)
	}
	return p
}

func decide(d plugin.Definition, cfg *config.Config) (plugin.Spec, error) {
	var spec plugin.Spec
	err := protect(func() error {
		var err error
		spec, err = d.Select(cfg)
		return err
	})
	if err != nil {
		return plugin.Spec{}, &LifecycleError{ErrConfig, "decide", d.ID, err}
	}
	return spec, nil
}

func (b *Builder) compile(ctx context.Context, cfg *config.Config) (graph, error) {
	budget := b.opts.budget()
	var g graph
	var nodes []*entry
	byID := make(map[string]*entry)
	providers := make(map[string][]*entry)
	for _, d := range b.defs {
		if err := ctx.Err(); err != nil {
			return graph{}, err
		}
		spec, err := decide(d, cfg)
		if err != nil {
			return graph{}, err
		}
		if !spec.Enabled {
			byID[d.ID] = nil
			g.skipped = append(g.skipped, Skip{d.ID, spec.Reason})
			continue
		}
		if spec.IntakeBlock < 0 || spec.IntakeBlock >= budget.ShutdownTimeout-budget.CloseReserve {
			return graph{}, fmt.Errorf("%w: %s intake block %s must be shorter than stop deadline %s", ErrConfig, d.ID, spec.IntakeBlock, budget.ShutdownTimeout-budget.CloseReserve)
		}
		if spec.New == nil {
			return graph{}, fmt.Errorf("%w: %s has no factory", ErrDefinition, d.ID)
		}
		spec.Provides = slices.Clone(spec.Provides)
		spec.Requires = slices.Clone(spec.Requires)
		spec.Optional = slices.Clone(spec.Optional)
		spec.After = slices.Clone(spec.After)
		spec.CloseBefore = slices.Clone(spec.CloseBefore)
		spec.Constraints = slices.Clone(spec.Constraints)
		for _, key := range d.Context {
			port := key.Port()
			if !slices.Contains(spec.Requires, port) && !slices.Contains(spec.Optional, port) {
				spec.Optional = append(spec.Optional, port)
			}
		}
		e := &entry{id: d.ID, spec: spec}
		nodes = append(nodes, e)
		byID[e.id] = e
		for _, p := range spec.Provides {
			if !p.Valid() || !validName.MatchString(p.Name()) {
				return graph{}, fmt.Errorf("%w: %s provides %v", ErrDefinition, e.id, p)
			}
			for _, other := range providers[p.Name()] {
				if other == e || !p.Grouped() || !slices.Contains(other.spec.Provides, p) {
					return graph{}, fmt.Errorf("%w: %s and %s provide %s", ErrConflict, other.id, e.id, p.Name())
				}
			}
			providers[p.Name()] = append(providers[p.Name()], e)
		}
	}
	if err := b.validateHealth(byID); err != nil {
		return graph{}, err
	}
	if err := protect(func() error { return b.checkActivation(cfg, byID) }); err != nil {
		return graph{}, err
	}
	for _, e := range nodes {
		if err := e.link(providers, byID); err != nil {
			return graph{}, err
		}
	}
	order, err := sortEntries(nodes, false)
	if err != nil {
		return graph{}, err
	}
	for _, e := range order {
		// 只继承资源依赖显式引入的上下文，菱形依赖只绑定一次。
		for _, d := range e.resources {
			for _, k := range d.bindings {
				if !slices.Contains(e.bindings, k) {
					e.bindings = append(e.bindings, k)
				}
			}
		}
		for _, p := range slices.Concat(e.spec.Requires, e.spec.Optional) {
			if p.BindsContext() && !slices.Contains(e.bindings, p) {
				e.bindings = append(e.bindings, p)
			}
		}
	}
	g.order = order
	g.releaseOrder, err = sortEntries(order, true)
	if err != nil {
		return graph{}, fmt.Errorf("close: %w", err)
	}
	slices.Reverse(g.releaseOrder)
	return g, nil
}

func (e *entry) link(providers map[string][]*entry, byID map[string]*entry) error {
	add := func(d *entry, kind, capability string) {
		if d != nil {
			e.edges = append(e.edges, Edge{d.id, kind, capability})
			if kind != "after" && !slices.Contains(e.resources, d) {
				e.resources = append(e.resources, d)
			}
		}
		if d != nil && !slices.Contains(e.deps, d) {
			e.deps = append(e.deps, d)
		}
	}
	seen := make(map[string]bool)
	for _, p := range slices.Concat(e.spec.Requires, e.spec.Optional) {
		if !p.Valid() || !validName.MatchString(p.Name()) || seen[p.Name()] {
			return fmt.Errorf("%w: %s invalid or repeated requirement %v", ErrDefinition, e.id, p)
		}
		seen[p.Name()] = true
		sources := providers[p.Name()]
		if len(sources) == 0 {
			if slices.Contains(e.spec.Optional, p) {
				continue
			}
			return fmt.Errorf("%w: %s requires %v", ErrMissing, e.id, p)
		}
		for _, d := range sources {
			if !slices.Contains(d.spec.Provides, p) {
				return fmt.Errorf("%w: %s requires %v, incompatible provider %s", ErrConflict, e.id, p, d.id)
			}
			kind := "requires"
			if slices.Contains(e.spec.Optional, p) {
				kind = "optional"
			}
			add(d, kind, p.Name())
		}
	}
	for _, rule := range e.spec.Constraints {
		if !rule.IfPresent.Valid() || !validName.MatchString(rule.IfPresent.Name()) || !slices.Contains(e.spec.Optional, rule.Require) && !slices.Contains(e.spec.Requires, rule.Require) {
			return fmt.Errorf("%w: %s invalid constraint %v", ErrDefinition, e.id, rule)
		}
		for _, source := range providers[rule.IfPresent.Name()] {
			if !slices.Contains(source.spec.Provides, rule.IfPresent) || !slices.Contains(source.spec.Provides, rule.Require) {
				return fmt.Errorf("%w: %s requires %s to also provide %v", ErrConflict, e.id, source.id, rule.Require)
			}
		}
	}
	for _, id := range e.spec.After {
		d, ok := byID[id]
		if !ok {
			return fmt.Errorf("%w: %s after unknown %s", ErrMissing, e.id, id)
		}
		add(d, "after", "")
	}
	e.releaseDeps = slices.Clone(e.resources)
	for _, id := range e.spec.CloseBefore {
		d, ok := byID[id]
		if !ok {
			return fmt.Errorf("%w: %s close before unknown %s", ErrMissing, e.id, id)
		}
		if d != nil && !slices.Contains(e.releaseDeps, d) {
			e.releaseDeps = append(e.releaseDeps, d)
			e.edges = append(e.edges, Edge{id, "close_before", ""})
		}
	}
	return nil
}

// 每轮只取注册序最小的可用节点。插件清单很小，避免维护第二套优先级。
func sortEntries(nodes []*entry, closing bool) ([]*entry, error) {
	predecessors := func(e *entry) []*entry {
		if closing {
			return e.releaseDeps
		}
		return e.deps
	}
	done := make(map[*entry]bool)
	order := make([]*entry, 0, len(nodes))
	pending := func(e *entry) bool { return !done[e] }
	for len(order) < len(nodes) {
		var blocked *entry
		for _, e := range nodes {
			if done[e] {
				continue
			}
			if slices.ContainsFunc(predecessors(e), pending) {
				blocked = e
				continue
			}

			order = append(order, e)
			done[e] = true
			blocked = nil
			break
		}
		if blocked != nil {
			// 残图中的每个节点都至少有一条未满足的边，沿边必能走到真实环路。
			var path, causes []string
			for {
				if i := slices.Index(path, blocked.id); i >= 0 {
					return nil, fmt.Errorf("%w: %s (%s)", ErrCycle, strings.Join(append(path[i:], blocked.id), " -> "), strings.Join(causes[i:], ", "))
				}
				path = append(path, blocked.id)
				parents := predecessors(blocked)
				next := parents[slices.IndexFunc(parents, pending)]
				for _, edge := range blocked.edges {
					if edge.Provider == next.id && (!closing || edge.Kind != "after") {
						causes = append(causes, strings.TrimSpace(edge.Kind+" "+edge.Capability))
						break
					}
				}
				blocked = next
			}
		}
	}
	return order, nil
}
