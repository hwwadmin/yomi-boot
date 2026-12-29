package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// Plan 不携带工厂、配置或运行期资源。Steps 的逆序即释放顺序。
type Plan struct {
	Steps   []Step
	Skipped []Skip
}
type Step struct {
	ID        string
	DependsOn []string
	Provides  []string
	Requires  []string
	Optional  []string
}
type Skip struct{ ID, Reason string }

type entry struct {
	id   string
	spec plugin.Spec
	deps []*entry
}
type graph struct {
	order   []*entry
	skipped []Skip
}

func (g graph) plan() Plan {
	p := Plan{Skipped: slices.Clone(g.skipped)}
	for _, e := range g.order {
		s := Step{ID: e.id}
		for _, d := range e.deps {
			s.DependsOn = append(s.DependsOn, d.id)
		}
		for _, k := range e.spec.Provides {
			s.Provides = append(s.Provides, k.Name())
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

func compile(ctx context.Context, defs []plugin.Definition, cfg *config.Config) (graph, error) {
	var g graph
	var nodes []*entry
	byID := make(map[string]*entry)
	providers := make(map[string]*entry)
	for _, d := range defs {
		if err := ctx.Err(); err != nil {
			return graph{}, err
		}
		var spec plugin.Spec
		err := protect(func() error {
			var err error
			spec, err = d.Decide(cfg.Clone())
			return err
		})
		if err != nil {
			return graph{}, &LifecycleError{ErrConfig, "decide", d.ID, err}
		}
		if !spec.Enabled {
			byID[d.ID] = nil
			g.skipped = append(g.skipped, Skip{d.ID, spec.Reason})
			continue
		}
		if spec.New == nil {
			return graph{}, fmt.Errorf("%w: %s has no factory", ErrDefinition, d.ID)
		}
		spec.Provides = slices.Clone(spec.Provides)
		spec.Requires = slices.Clone(spec.Requires)
		spec.Optional = slices.Clone(spec.Optional)
		spec.After = slices.Clone(spec.After)
		e := &entry{id: d.ID, spec: spec}
		nodes = append(nodes, e)
		byID[e.id] = e
		for _, p := range spec.Provides {
			if !p.Valid() || !validName.MatchString(p.Name()) {
				return graph{}, fmt.Errorf("%w: %s provides %v", ErrDefinition, e.id, p)
			}
			if other := providers[p.Name()]; other != nil {
				return graph{}, fmt.Errorf("%w: %s and %s provide %s", ErrConflict, other.id, e.id, p.Name())
			}
			providers[p.Name()] = e
		}
	}
	for _, e := range nodes {
		if err := e.link(providers, byID); err != nil {
			return graph{}, err
		}
	}
	order, err := sortEntries(nodes)
	g.order = order
	return g, err
}

func (e *entry) link(providers, byID map[string]*entry) error {
	add := func(d *entry) {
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
		d := providers[p.Name()]
		if d == nil {
			if slices.Contains(e.spec.Optional, p) {
				continue
			}
			return fmt.Errorf("%w: %s requires %v", ErrMissing, e.id, p)
		}
		if !slices.Contains(d.spec.Provides, p) {
			return fmt.Errorf("%w: %s requires %v, incompatible provider %s", ErrConflict, e.id, p, d.id)
		}
		add(d)
	}
	for _, id := range e.spec.After {
		d, ok := byID[id]
		if !ok {
			return fmt.Errorf("%w: %s after unknown %s", ErrMissing, e.id, id)
		}
		add(d)
	}
	return nil
}

// 每轮只取注册序最小的可用节点。插件清单很小，避免维护第二套优先级。
func sortEntries(nodes []*entry) ([]*entry, error) {
	done := make(map[*entry]bool)
	order := make([]*entry, 0, len(nodes))
	pending := func(e *entry) bool { return !done[e] }
	for len(order) < len(nodes) {
		var blocked *entry
		for _, e := range nodes {
			if done[e] {
				continue
			}
			if slices.ContainsFunc(e.deps, pending) {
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
			var path []string
			for {
				if i := slices.Index(path, blocked.id); i >= 0 {
					return nil, fmt.Errorf("%w: %s", ErrCycle, strings.Join(append(path[i:], blocked.id), " -> "))
				}
				path = append(path, blocked.id)
				blocked = blocked.deps[slices.IndexFunc(blocked.deps, pending)]
			}
		}
	}
	return order, nil
}
