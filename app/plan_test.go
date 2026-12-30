package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func def(id string, provides, requires []capability.Port) plugin.Definition {
	return plugin.Fixed(id, plugin.Spec{Mode: plugin.ModeEnabled, Provides: provides, Requires: requires, New: func() plugin.Unit { panic("plan must not construct units") }})
}

func ports(names ...string) []capability.Port {
	var ps []capability.Port
	for _, n := range names {
		ps = append(ps, capability.Define[string](n).Port())
	}
	return ps
}

func TestPlan(t *testing.T) {
	b := New(Options{})
	if err := b.Use(
		def("http.listen", nil, ports("http.handler")),
		def("httprecord", ports("record.service"), ports("record.handler")),
		def("admin.record-handler", ports("record.handler"), ports("db.primary")),
		def("admin.api", ports("http.handler"), ports("tx.primary", "record.service")),
		def("tx", ports("tx.primary"), ports("db.primary")),
		def("db", nil, nil), def("unused", nil, nil),
		plugin.Fixed("oss", plugin.Disabled("off")),
	); err != nil {
		t.Fatal(err)
	}
	if err := b.Replace("db", def("db", ports("db.primary"), nil)); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove("unused"); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	p := r.Plan()
	for _, s := range p.Steps {
		ids = append(ids, s.ID)
	}
	if !reflect.DeepEqual(ids, []string{"db", "admin.record-handler", "httprecord", "tx", "admin.api", "http.listen"}) || len(p.Skipped) != 1 {
		t.Fatalf("%+v", p)
	}
	p.Steps[0].ID = "x"
	if r.Plan().Steps[0].ID != "db" {
		t.Fatal("plan was mutated")
	}
	if !errors.Is(b.Remove("db"), ErrState) {
		t.Fatal("builder must be frozen")
	}
}

func TestInvalidPlan(t *testing.T) {
	group := capability.DefineGroup[string]("x").Port()
	other := capability.DefineGroup[int]("x").Port()
	constraint := plugin.Fixed("check", plugin.Spec{
		Mode: plugin.ModeEnabled, Optional: ports("ack"),
		Advanced: plugin.AdvancedOptions{Constraints: []plugin.Constraint{{IfPresent: ports("sender")[0], Require: ports("ack")[0]}}},
		New:      func() plugin.Unit { panic("build must not create units") },
	})
	for _, tc := range []struct {
		name string
		defs []plugin.Definition
		want error
	}{
		{"duplicate", []plugin.Definition{def("a", nil, nil), def("a", nil, nil)}, ErrDefinition},
		{"missing", []plugin.Definition{def("a", nil, ports("b"))}, ErrMissing},
		{"disabled", []plugin.Definition{def("a", nil, ports("b")), plugin.Fixed("b", plugin.Disabled("off"))}, ErrMissing},
		{"group vs single", []plugin.Definition{def("a", []capability.Port{group}, nil), def("b", ports("x"), nil)}, ErrConflict},
		{"group type", []plugin.Definition{def("a", []capability.Port{group}, nil), def("b", []capability.Port{other}, nil)}, ErrConflict},
		{"different provider", []plugin.Definition{def("a", ports("sender"), nil), def("b", ports("ack"), nil), constraint}, ErrConflict},
		{"duplicate provider", []plugin.Definition{def("a", ports("x"), nil), def("b", ports("x"), nil)}, ErrConflict},
		{"wrong type", []plugin.Definition{def("a", ports("x"), nil), def("b", nil, []capability.Port{capability.Define[int]("x").Port()})}, ErrConflict},
		{"cycle", []plugin.Definition{def("a", ports("x"), ports("y")), def("b", ports("y"), ports("x"))}, ErrCycle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := New(Options{})
			err := b.Use(tc.defs...)
			if err == nil {
				_, err = b.Build(context.Background())
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v", err)
			}
			if tc.want == ErrCycle && !strings.Contains(err.Error(), " -> ") {
				t.Fatal(err)
			}
		})
	}
}

func TestScopeRejectsIncompletePublish(t *testing.T) {
	for _, mode := range []string{"missing", "duplicate", "undeclared", "optional"} {
		t.Run(mode, func(t *testing.T) {
			b := New(Options{})
			key := capability.Define[string]("key")
			spec := plugin.Spec{Mode: plugin.ModeEnabled, Provides: ports("key"), Optional: ports("other")}
			spec.New = func() plugin.Unit {
				return &plugin.Resource{Open: func(_ context.Context, s plugin.Scope) error {
					switch mode {
					case "missing":
						return nil
					case "duplicate":
						_ = plugin.Provide(s, key, "value")
					case "undeclared":
						_, _ = plugin.Get(s, key)
					case "optional":
						if _, ok, err := plugin.Find(s, capability.Define[string]("other")); ok || err != nil {
							return errors.New("expected empty")
						}
					}
					return plugin.Provide(s, key, "value")
				}}
			}
			var r *Runtime
			job := workerUnit("probe", &testUnit{start: func(g plugin.Tasks) error {
				return g.Loop("once", func(plugin.Work) error { r.RequestStop(nil); return nil })
			}})
			if err := b.Use(plugin.Fixed("x", spec), job); err != nil {
				t.Fatal(err)
			}
			var err error
			r, err = b.Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := ErrContract
			if mode == "optional" {
				want = nil
			}
			if err = r.Run(t.Context()); !errors.Is(err, want) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestBuilderEditsAndBudgets(t *testing.T) {
	b := New(Options{})
	if err := b.Use(def("db", ports("db"), nil), def("writer", nil, ports("db"))); err != nil {
		t.Fatal(err)
	}
	if err := b.Replace("absent", def("absent", nil, nil)); !errors.Is(err, ErrDefinition) {
		t.Fatal(err)
	}
	if err := b.Replace("db", def("other", nil, nil)); !errors.Is(err, ErrDefinition) {
		t.Fatal(err)
	}
	if err := b.ReplaceImplementation("absent", func() plugin.Unit { return &testUnit{} }); !errors.Is(err, ErrDefinition) {
		t.Fatal(err)
	}
	if err := b.ReplaceImplementation("db", nil); !errors.Is(err, ErrDefinition) {
		t.Fatal(err)
	}
	if err := b.Remove("db"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Build(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if _, err := b.Build(t.Context()); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
	if err := b.ReplaceImplementation("writer", func() plugin.Unit { return &testUnit{} }); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
	if _, err := New(Options{ShutdownTimeout: 100, StopReserve: 50, CloseReserve: 50}).Build(t.Context()); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}

func TestPlanExplainsDependenciesAndShutdown(t *testing.T) {
	worker := plugin.Fixed("job", plugin.Spec{Entry: plugin.Worker, Mode: plugin.ModeEnabled, Requires: ports("data"), Optional: ports("log", "audit"), Advanced: plugin.AdvancedOptions{After: []string{"db"}}, New: func() plugin.Unit { panic("dry run") }})
	r := build(t, Options{ShutdownTimeout: 8 * time.Second}, worker, def("db", ports("data", "log"), nil))
	p := r.Plan()
	step := p.Steps[1]
	want := []Edge{{"db", "requires", "data"}, {"db", "optional", "log"}, {"db", "after", ""}}
	if !reflect.DeepEqual(step.Edges, want) || len(step.DependsOn) != 1 || step.Entry != plugin.Worker || p.Providers["data"] != "db" || p.Budget.CloseReserve != 2*time.Second || !reflect.DeepEqual(p.CloseOrder, []string{"job", "db"}) {
		t.Fatal(p)
	}
	step.Edges[0].Provider = "other"
	p.Providers["data"] = "other"
	p.CloseOrder[0] = "other"
	if next := r.Plan(); next.Providers["data"] != "db" || next.CloseOrder[0] != "job" || !reflect.DeepEqual(next.Steps[1].Edges, want) {
		t.Fatal(next)
	}
}

type switchSettings struct {
	Enabled bool `mapstructure:"enabled"`
}

func (switchSettings) Validate() error { return nil }

func switchSection() config.Section {
	return plugin.Settings[switchSettings]("demo")
}

func TestRemovedPluginExplicitConfig(t *testing.T) {
	t.Setenv("YOMI_SWITCH", "tRuE")
	for _, tc := range []struct {
		body     string
		conflict bool
	}{
		{"demo: {enabled: true}", true},
		{"demo: {enabled: 'TrUe'}", true},
		{"demo: {enabled: '${YOMI_SWITCH:false}'}", true},
		{"demo: {enabled: false}", false},
		{"{}", false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yml")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			b := New(Options{ConfigPath: path})
			if err := b.Section(switchSection); err != nil {
				t.Fatal(err)
			}
			d := plugin.Configured("sample", "demo", func(*switchSettings) plugin.Spec { panic("removed") }).ActivatedBy("demo.enabled")
			if err := b.Use(d, workerUnit("unrelated", &testUnit{})); err != nil {
				t.Fatal(err)
			}
			if err := b.Remove("sample"); err != nil {
				t.Fatal(err)
			}
			_, err := b.Build(t.Context())
			if tc.conflict {
				if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "demo.enabled") {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOptionalProviderFailureAbortsInit(t *testing.T) {
	cause := errors.New("log unavailable")
	logger := plugin.Fixed("logger", plugin.Value(capability.Define[string]("log"), nil, func(context.Context, plugin.Scope) (string, error) { return "", cause }, nil))
	consumer := plugin.Fixed("job", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Optional: ports("log"), New: func() plugin.Unit { t.Error("consumer started"); return &testUnit{} }})
	if err := build(t, Options{}, consumer, logger).Run(t.Context()); !errors.Is(err, cause) {
		t.Fatal(err)
	}
}

func TestSeparateCloseOrder(t *testing.T) {
	a := closeBefore(unit("a", &testUnit{}), "b")
	b := unit("b", &testUnit{}, "a")
	p := build(t, Options{}, b, a).Plan()
	if p.Steps[0].ID != "a" || !reflect.DeepEqual(p.CloseOrder, []string{"a", "b"}) {
		t.Fatal(p)
	}
	builder := New(Options{})
	if err := builder.Use(a, closeBefore(b, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := builder.Build(t.Context()); !errors.Is(err, ErrCycle) || !strings.Contains(err.Error(), "close_before") || strings.Contains(err.Error(), "after") {
		t.Fatal(err)
	}
}

func TestScopedConfigAndReplacementContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.yml")
	if err := os.WriteFile(path, []byte("a: {value: one}\nb: {value: two}\nc: {value: three}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	type section struct{ Value string }
	b := New(Options{ConfigPath: path})
	for _, name := range []string{"a", "b", "c"} {
		if err := b.Section(func() config.Section { return config.NewSection(name, &section{}, nil) }); err != nil {
			t.Fatal(err)
		}
	}
	scoped := plugin.Definition{ID: "reader", Sections: []string{"b", "a"}, Decide: func(c *config.Config) (plugin.Spec, error) {
		if !reflect.DeepEqual(c.Keys(), []string{"a", "b"}) || c.Has("c") || c.Supplied("c.value") || !c.Supplied("b.value") {
			t.Fatal(c.Keys())
		}
		config.MustSection[section](c, "a").Value = "changed"
		return plugin.Disabled("ok"), nil
	}}
	second := plugin.Configured("second", "a", func(c *section) plugin.Spec {
		if c.Value != "one" {
			t.Fatal(c)
		}
		return plugin.Disabled("ok")
	})
	key := capability.Define[capability.ContextBinder]("preset")
	original := def("target", nil, nil).WithOptional(key.Port())
	if err := b.Use(scoped, second, original); err != nil {
		t.Fatal(err)
	}
	for _, keys := range [][]capability.Port{nil, {key.Port()}, {}, nil} {
		d := def("target", nil, nil).WithOptional(keys...)
		if err := b.Replace("target", d); err != nil {
			t.Fatal(err)
		}
		spec, err := b.defs[b.index("target")].Select(nil)
		if err != nil || !slices.Equal(spec.Optional, keys) {
			t.Fatal(keys)
		}
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Plan().Steps[0].Optional) != 0 {
		t.Fatal(r.Plan())
	}
}

func TestSharedActivationRequiresEffectiveOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("demo: {enabled: true}"), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback := plugin.Fixed("other", plugin.Spec{Mode: plugin.ModeFallback, New: func() plugin.Unit { return &testUnit{} }})
	for _, tc := range []struct {
		name        string
		replacement plugin.Definition
		want        error
	}{
		{"explicit", def("other", nil, nil).ActivatedBy("demo.enabled"), nil},
		{"no implicit ownership", def("other", nil, nil), ErrConfig},
		{"opt out", def("other", nil, nil).ActivatedBy("demo.enabled").ActivatedBy(), ErrConfig},
		{"disabled", plugin.Fixed("other", plugin.Disabled("off")), ErrConfig},
		{"fallback", fallback.ActivatedBy("demo.enabled"), ErrConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := New(Options{ConfigPath: path})
			if err := b.Section(switchSection); err != nil {
				t.Fatal(err)
			}
			if err := b.Use(def("first", nil, nil).ActivatedBy("demo.enabled"), def("other", nil, nil).ActivatedBy("demo.enabled")); err != nil {
				t.Fatal(err)
			}
			if err := b.Remove("first"); err != nil {
				t.Fatal(err)
			}
			if err := b.Replace("other", tc.replacement); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Build(t.Context()); !errors.Is(err, tc.want) {
				t.Fatalf("Build = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReplaceImplementationKeepsFallbackAndContracts(t *testing.T) {
	for _, mode := range []string{"active", "fallback", "full replacement", "remove and readd"} {
		t.Run(mode, func(t *testing.T) {
			b := New(Options{AllowNoEntry: true})
			var created string
			factory := func(name string) func() plugin.Unit {
				return func() plugin.Unit { created = name; return &testUnit{} }
			}
			state := plugin.ModeEnabled
			if mode == "fallback" {
				state = plugin.ModeFallback
			}
			original := plugin.Fixed("service", plugin.Spec{Mode: state, New: factory("original")}).
				WithOptional(capability.Define[capability.ContextBinder]("logger").Port())
			if err := b.Use(original); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"first", "second"} {
				if err := b.ReplaceImplementation("service", factory(name)); err != nil {
					t.Fatal(err)
				}
			}
			fresh := plugin.Fixed("service", plugin.Spec{Mode: plugin.ModeEnabled, New: factory("fresh")})
			want, binding := "second", true
			switch mode {
			case "fallback":
				want = "original"
			case "full replacement":
				if err := b.Replace("service", fresh); err != nil {
					t.Fatal(err)
				}
				want, binding = "fresh", false
			case "remove and readd":
				if err := b.Remove("service"); err != nil {
					t.Fatal(err)
				}
				if err := b.Use(fresh); err != nil {
					t.Fatal(err)
				}
				want, binding = "fresh", false
			}
			r, err := b.Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			step := r.Plan().Steps[0]
			if created != "" || slices.Contains(step.Optional, "logger") != binding || step.Fallback != (mode == "fallback") {
				t.Fatal(created, step)
			}
			go func() {
				select {
				case <-r.open:
					r.RequestStop(nil)
				case <-r.done:
				}
			}()
			if err := r.Run(t.Context()); err != nil || created != want {
				t.Fatalf("created=%s, want=%s err=%v", created, want, err)
			}
		})
	}
}

func TestEntryRegistrationIsPerPlugin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		worker plugin.Definition
	}{
		{"no-start", plugin.Fixed("empty", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, New: func() plugin.Unit { return &plugin.Resource{} }})},
		{"no-task", plugin.Job("empty", nil, func(plugin.Scope) plugin.StartFunc {
			return func(context.Context, plugin.Tasks) error { return nil }
		})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r *Runtime
			good := plugin.Job("good", nil, func(plugin.Scope) plugin.StartFunc {
				return func(_ context.Context, g plugin.Tasks) error {
					return g.Loop("ok", func(plugin.Work) error { r.RequestStop(nil); return nil })
				}
			})
			r = build(t, Options{}, good, tc.worker)
			if err := r.Run(t.Context()); !errors.Is(err, ErrContract) || !strings.Contains(err.Error(), "empty") {
				t.Fatal(err)
			}
		})
	}
}

func TestAdapterSelectionFollowsLiveConsumers(t *testing.T) {
	out, mid, guard := capability.Define[string]("out").Port(), capability.Define[string]("mid").Port(), capability.Define[string]("guard").Port()
	makeAdapter := func(id string, p capability.Port, requires ...capability.Port) plugin.Definition {
		return plugin.Fixed(id, plugin.Spec{Mode: plugin.ModeOnDemand, Provides: []capability.Port{p}, Requires: requires, New: func() plugin.Unit { panic("dry run") }})
	}
	for _, present := range []bool{true, false} {
		b := New(Options{})
		job := plugin.Fixed("worker", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Advanced: plugin.AdvancedOptions{RunIfAvailable: []capability.Port{guard}}, Requires: []capability.Port{out}, New: func() plugin.Unit { panic("dry run") }})
		if err := b.Use(makeAdapter("outer", out, mid), makeAdapter("inner", mid), job); err != nil {
			t.Fatal(err)
		}
		if present {
			if err := b.Use(def("guard", []capability.Port{guard}, nil)); err != nil {
				t.Fatal(err)
			}
		}
		r, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p := r.Plan()
		if present {
			if p.Providers["out"] != "outer" || p.Providers["mid"] != "inner" || len(p.Skipped) != 0 {
				t.Fatal(p)
			}
			for _, step := range p.Steps {
				if want := map[string]string{"outer": "worker", "inner": "outer"}[step.ID]; want != "" && (!step.OnDemand || !slices.Equal(step.RequestedBy, []string{want})) {
					t.Fatal(step)
				}
			}
		} else if len(p.Steps) != 0 || len(p.Skipped) != 3 {
			t.Fatal(p)
		}
	}
}

func TestPlanExplainsActiveSelections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("demo: {enabled: 'tRuE'}"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(Options{ConfigPath: path})
	if err := b.Section(switchSection); err != nil {
		t.Fatal(err)
	}
	dryRun := func() plugin.Unit { panic("plan only") }
	source := plugin.Fixed("adapter", plugin.Spec{Mode: plugin.ModeOnDemand, Provides: ports("data", "meta"), New: dryRun})
	job := plugin.Fixed("job", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Advanced: plugin.AdvancedOptions{RunIfAvailable: ports("data", "absent", "meta")}, New: dryRun}).ActivatedBy(" DEMO.Enabled ", "demo.other", "demo.enabled")
	if err := b.Use(job, source, def("reader", nil, ports("data"))); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		p := r.Plan()
		j, a := p.Steps[0], p.Steps[1]
		if j.ID != "job" || len(j.Edges) != 0 || !slices.Equal(j.ActivationKeys, []string{"demo.enabled", "demo.other"}) ||
			!slices.Equal(j.ActivatedBy, []string{"demo.enabled"}) || !slices.Equal(j.RunIfAvailable, []string{"data", "absent", "meta"}) ||
			!slices.Equal(j.MatchedBy, []string{"data", "meta"}) || !a.OnDemand || !slices.Equal(a.RequestedBy, []string{"job", "reader"}) {
			t.Fatal(p)
		}
		for _, values := range [][]string{j.ActivationKeys, j.ActivatedBy, j.RunIfAvailable, j.MatchedBy, a.RequestedBy} {
			values[0] = "mutated"
		}
	}
}

func TestConditionalEntryChecksEveryCandidate(t *testing.T) {
	guard := capability.Define[string]("guard").Port()
	other := capability.Define[string]("other").Port()
	wrong := capability.Define[int]("guard").Port()
	group := capability.DefineGroup[string]("guard").Port()
	for _, tc := range []struct {
		name     string
		provided []capability.Port
		onDemand bool
		want     error
	}{
		{"absent", ports("unrelated"), true, nil},
		{"matching adapter", []capability.Port{guard}, true, nil},
		{"different type", []capability.Port{wrong}, false, ErrConflict},
		{"different group", []capability.Port{group}, true, ErrConflict},
		{"match cannot mask conflict", []capability.Port{other, wrong}, true, ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := New(Options{})
			factory := func() plugin.Unit { panic("dry run") }
			worker := plugin.Fixed("job", plugin.Spec{
				Mode: plugin.ModeEnabled, Entry: plugin.Worker, New: factory,
				Advanced: plugin.AdvancedOptions{RunIfAvailable: []capability.Port{other, guard}},
			})
			mode := plugin.ModeEnabled
			if tc.onDemand {
				mode = plugin.ModeOnDemand
			}
			source := plugin.Fixed("source", plugin.Spec{
				Mode: mode, Provides: tc.provided, New: factory,
			})
			if err := b.Use(worker, source); err != nil {
				t.Fatal(err)
			}
			r, err := b.Build(t.Context())
			if !errors.Is(err, tc.want) {
				t.Fatalf("Build = %v, want %v", err, tc.want)
			}
			if err != nil {
				for _, detail := range []string{"job", "guard", "source"} {
					if !strings.Contains(err.Error(), detail) {
						t.Fatalf("missing %q in %v", detail, err)
					}
				}
				return
			}
			p := r.Plan()
			if tc.provided[0] == guard {
				if len(p.Steps) != 2 || len(p.Steps[0].Edges) != 0 || p.Providers["guard"] != "source" {
					t.Fatal(p)
				}
			} else if len(p.Steps) != 0 || len(p.Skipped) != 2 {
				t.Fatal(p)
			}
		})
	}
}

func TestEnabledRoleCannotBeSilentlyDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("demo: {enabled: true}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		section func() config.Section
	}{
		{"standard", func() config.Section { return plugin.Settings[switchSettings]("demo") }},
		{"worker", func() config.Section {
			return plugin.SettingsFor("demo", func(c switchSettings) []plugin.Role {
				if !c.Enabled {
					return nil
				}
				return []plugin.Role{{Switch: "enabled", Entry: plugin.Worker}}
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := New(Options{ConfigPath: path})
			if err := b.Section(tc.section); err != nil {
				t.Fatal(err)
			}
			definition := plugin.Configured("sync", "demo", func(*switchSettings) plugin.Spec { panic("replaced") }).ActivatedBy("demo.enabled")
			if err := b.Use(definition, workerUnit("other", &testUnit{})); err != nil {
				t.Fatal(err)
			}
			if err := b.Replace("sync", plugin.Fixed("sync", plugin.Disabled("not available"))); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Build(t.Context()); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "demo.enabled") {
				t.Fatalf("missing role: %v", err)
			}
		})
	}
}
