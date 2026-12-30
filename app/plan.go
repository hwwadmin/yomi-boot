package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/config"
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
	ActivationKeys []string // 声明可承接的配置角色
	ActivatedBy    []string // 本次实际满足的配置角色
	RunIfAvailable []string // 条件入口的候选能力
	MatchedBy      []string // 实际可用的候选能力
	OnDemand       bool
	RequestedBy    []string // 引入按需适配器的直接消费者 ID
	Constraints    []plugin.Constraint
	Fallback       bool
	Entry          plugin.EntryKind
	Edges          []Edge
	ID             string
	DependsOn      []string
	CloseBefore    []string
	Provides       []string
	Requires       []string
	Optional       []string
}
type Skip struct{ ID, Reason string }

type entry struct {
	id             string
	spec           plugin.Spec
	activationKeys []string
	activatedBy    []string
	matchedBy      []string
	requestedBy    []string
	deps           []*entry
	edges          []Edge
	resources      []*entry
	releaseDeps    []*entry
	bindings       []capability.Port
}

func appendUnique(values []string, value string) []string {
	if slices.Contains(values, value) {
		return values
	}
	return append(values, value)
}

type graph struct {
	order        []*entry
	releaseOrder []*entry
	skipped      []Skip
}

type providerIndex map[string][]*entry

// 先按名称找候选，再核对完整端口。只有没有同名提供者时才允许按缺席处理。
func (idx providerIndex) resolve(consumer string, port capability.Port) ([]*entry, error) {
	sources := idx[port.Name()]
	for _, source := range sources {
		if !slices.Contains(source.spec.Provides, port) {
			return nil, fmt.Errorf("%w: %s requires %v, incompatible provider %s", ErrConflict, consumer, port, source.id)
		}
	}
	return sources, nil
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
		s := Step{
			ID:             e.id,
			Entry:          e.spec.Entry,
			Fallback:       e.spec.Mode == plugin.ModeFallback,
			OnDemand:       e.spec.Mode == plugin.ModeOnDemand,
			ActivationKeys: slices.Clone(e.activationKeys),
			ActivatedBy:    slices.Clone(e.activatedBy),
			MatchedBy:      slices.Clone(e.matchedBy),
			RequestedBy:    slices.Clone(e.requestedBy),
			Constraints:    slices.Clone(e.spec.Advanced.Constraints),
			Edges:          slices.Clone(e.edges),
		}
		for _, k := range e.spec.Advanced.RunIfAvailable {
			s.RunIfAvailable = append(s.RunIfAvailable, k.Name())
		}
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

func normalizeSpec(d plugin.Definition, spec plugin.Spec, budget Budget) (plugin.Spec, error) {
	advanced := &spec.Advanced
	if block := advanced.IntakeBlock; block < 0 || block >= budget.ShutdownTimeout-budget.CloseReserve {
		return plugin.Spec{}, fmt.Errorf("%w: %s intake block %s must be shorter than stop deadline %s", ErrConfig, d.ID, block, budget.ShutdownTimeout-budget.CloseReserve)
	}
	if spec.New == nil {
		return plugin.Spec{}, fmt.Errorf("%w: %s has no factory", ErrDefinition, d.ID)
	}
	if spec.Entry != "" && spec.Entry != plugin.Worker && spec.Entry != plugin.Listener {
		return plugin.Spec{}, fmt.Errorf("%w: %s invalid entry %q", ErrDefinition, d.ID, spec.Entry)
	}
	for _, p := range spec.Provides {
		if !p.Valid() || !validName.MatchString(p.Name()) {
			return plugin.Spec{}, fmt.Errorf("%w: %s provides %v", ErrDefinition, d.ID, p)
		}
	}
	if spec.Mode == plugin.ModeOnDemand && (len(spec.Provides) == 0 || spec.Entry != "" || len(d.ActivationKeys) != 0) {
		return plugin.Spec{}, fmt.Errorf("%w: %s on-demand adapter must only provide capabilities", ErrDefinition, d.ID)
	}
	if len(advanced.RunIfAvailable) > 0 {
		if spec.Entry == "" || len(spec.Provides) > 0 {
			return plugin.Spec{}, fmt.Errorf("%w: %s conditional entry cannot provide outputs", ErrDefinition, d.ID)
		}
		for _, p := range advanced.RunIfAvailable {
			if !p.Valid() || !validName.MatchString(p.Name()) {
				return plugin.Spec{}, fmt.Errorf("%w: %s invalid activation port %v", ErrDefinition, d.ID, p)
			}
		}
	}
	spec.Provides = slices.Clone(spec.Provides)
	spec.Requires = slices.Clone(spec.Requires)
	spec.Optional = slices.Clone(spec.Optional)
	advanced.RunIfAvailable = slices.Clone(advanced.RunIfAvailable)
	advanced.After = slices.Clone(advanced.After)
	advanced.CloseBefore = slices.Clone(advanced.CloseBefore)
	advanced.Constraints = slices.Clone(advanced.Constraints)

	return spec, nil
}

func (b *Builder) compile(ctx context.Context, cfg *config.Config) (graph, error) {
	budget := b.opts.budget()
	var g graph
	var nodes []*entry
	byID := make(map[string]*entry)
	providers := make(providerIndex)
	for _, d := range b.defs {
		if err := ctx.Err(); err != nil {
			return graph{}, err
		}
		spec, err := decide(d.Definition, cfg)
		if err != nil {
			return graph{}, err
		}
		switch spec.Mode {
		case plugin.ModeDisabled:
			byID[d.ID] = nil
			g.skipped = append(g.skipped, Skip{d.ID, spec.Reason})
			continue
		case plugin.ModeEnabled, plugin.ModeOnDemand:
			if d.implementation != nil {
				spec.New = d.implementation
			}
		case plugin.ModeFallback:
			// 降级分支保留自己的工厂。
		default:
			return graph{}, fmt.Errorf("%w: %s invalid mode %d", ErrDefinition, d.ID, spec.Mode)
		}
		spec, err = normalizeSpec(d.Definition, spec, budget)
		if err != nil {
			return graph{}, err
		}
		e := &entry{id: d.ID, spec: spec}
		nodes = append(nodes, e)
		byID[e.id] = e
	}
	candidates := maps.Clone(byID)
	nodes, err := g.selectNodes(nodes, byID)
	if err != nil {
		return graph{}, err
	}
	if err := protect(func() error { return b.checkActivation(cfg, candidates, byID) }); err != nil {
		return graph{}, err
	}
	for _, e := range nodes {
		for _, p := range e.spec.Provides {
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

func (e *entry) link(providers providerIndex, byID map[string]*entry) error {
	add := func(d *entry, kind, name string) {
		if d != nil {
			e.edges = append(e.edges, Edge{d.id, kind, name})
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
		sources, err := providers.resolve(e.id, p)
		if err != nil {
			return err
		}
		optional := slices.Contains(e.spec.Optional, p)
		if len(sources) == 0 {
			if optional {
				continue
			}
			return fmt.Errorf("%w: %s requires %v", ErrMissing, e.id, p)
		}
		kind := "requires"
		if optional {
			kind = "optional"
		}
		for _, d := range sources {
			add(d, kind, p.Name())
		}
	}
	for _, rule := range e.spec.Advanced.Constraints {
		if !rule.IfPresent.Valid() || !validName.MatchString(rule.IfPresent.Name()) || !slices.Contains(e.spec.Optional, rule.Require) && !slices.Contains(e.spec.Requires, rule.Require) {
			return fmt.Errorf("%w: %s invalid constraint %v", ErrDefinition, e.id, rule)
		}
		sources, err := providers.resolve(e.id, rule.IfPresent)
		if err != nil {
			return err
		}
		for _, source := range sources {
			if !slices.Contains(source.spec.Provides, rule.Require) {
				return fmt.Errorf("%w: %s requires %s to also provide %v", ErrConflict, e.id, source.id, rule.Require)
			}
		}
	}
	for _, id := range e.spec.Advanced.After {
		d, ok := byID[id]
		if !ok {
			return fmt.Errorf("%w: %s after unknown %s", ErrMissing, e.id, id)
		}
		add(d, "after", "")
	}
	e.releaseDeps = slices.Clone(e.resources)
	for _, id := range e.spec.Advanced.CloseBefore {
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

// 条件入口没有输出，先按可用能力裁剪。再沿其余节点的输入找到实际需要的适配器。
func (g *graph) selectNodes(nodes []*entry, byID map[string]*entry) ([]*entry, error) {
	available := make(providerIndex)
	for _, e := range nodes {
		for _, p := range e.spec.Provides {
			available[p.Name()] = append(available[p.Name()], e)
		}
	}
	var queue []*entry
	for _, e := range nodes {
		if e.spec.Mode == plugin.ModeOnDemand {
			continue
		}
		guard := e.spec.Advanced.RunIfAvailable
		for _, p := range guard {
			sources, err := available.resolve(e.id, p)
			if err != nil {
				return nil, err
			}
			if len(sources) > 0 {
				e.matchedBy = appendUnique(e.matchedBy, p.Name())
			}
		}
		if len(guard) > 0 && len(e.matchedBy) == 0 {
			reason := e.spec.Reason
			if reason == "" {
				reason = fmt.Sprintf("no provider for %v", guard)
			}
			g.skipped = append(g.skipped, Skip{e.id, reason})
			byID[e.id] = nil
			continue
		}
		queue = append(queue, e)
	}
	for i := 0; i < len(queue); i++ {
		consumer := queue[i]
		spec := consumer.spec
		inputs := slices.Concat(spec.Requires, spec.Optional, spec.Advanced.RunIfAvailable)
		for _, rule := range spec.Advanced.Constraints {
			inputs = append(inputs, rule.IfPresent)
		}
		for _, p := range inputs {
			for _, d := range available[p.Name()] {
				if d.spec.Mode != plugin.ModeOnDemand {
					continue
				}
				if len(d.requestedBy) == 0 {
					queue = append(queue, d)
				}
				d.requestedBy = appendUnique(d.requestedBy, consumer.id)
			}
		}
	}
	return slices.DeleteFunc(nodes, func(e *entry) bool {
		if e.spec.Mode == plugin.ModeOnDemand && len(e.requestedBy) == 0 {
			byID[e.id] = nil
			g.skipped = append(g.skipped, Skip{e.id, "no consumer requests this adapter"})
		}
		return byID[e.id] == nil
	}), nil
}
