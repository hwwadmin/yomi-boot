package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func def(id string, provides, requires []plugin.Port) plugin.Definition {
	return plugin.Fixed(id, plugin.Spec{Enabled: true, Provides: provides, Requires: requires, New: func() plugin.Unit { panic("plan must not construct units") }})
}

func ports(names ...string) []plugin.Port {
	var ps []plugin.Port
	for _, n := range names {
		ps = append(ps, plugin.Define[string](n).Port())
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
	group := plugin.DefineGroup[string]("x").Port()
	other := plugin.DefineGroup[int]("x").Port()
	constraint := plugin.Fixed("check", plugin.Spec{
		Enabled: true, Optional: ports("ack"),
		Constraints: []plugin.Constraint{{IfPresent: ports("sender")[0], Require: ports("ack")[0]}},
		New:         func() plugin.Unit { panic("build must not create units") },
	})
	for _, tc := range []struct {
		name string
		defs []plugin.Definition
		want error
	}{
		{"duplicate", []plugin.Definition{def("a", nil, nil), def("a", nil, nil)}, ErrDefinition},
		{"missing", []plugin.Definition{def("a", nil, ports("b"))}, ErrMissing},
		{"disabled", []plugin.Definition{def("a", nil, ports("b")), plugin.Fixed("b", plugin.Disabled("off"))}, ErrMissing},
		{"group vs single", []plugin.Definition{def("a", []plugin.Port{group}, nil), def("b", ports("x"), nil)}, ErrConflict},
		{"group type", []plugin.Definition{def("a", []plugin.Port{group}, nil), def("b", []plugin.Port{other}, nil)}, ErrConflict},
		{"different provider", []plugin.Definition{def("a", ports("sender"), nil), def("b", ports("ack"), nil), constraint}, ErrConflict},
		{"duplicate provider", []plugin.Definition{def("a", ports("x"), nil), def("b", ports("x"), nil)}, ErrConflict},
		{"wrong type", []plugin.Definition{def("a", ports("x"), nil), def("b", nil, []plugin.Port{plugin.Define[int]("x").Port()})}, ErrConflict},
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
			key := plugin.Define[string]("key")
			spec := plugin.Spec{Enabled: true, Provides: ports("key"), Optional: ports("other")}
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
						if _, ok, err := plugin.Find(s, plugin.Define[string]("other")); ok || err != nil {
							return errors.New("expected empty")
						}
					}
					return plugin.Provide(s, key, "value")
				}}
			}
			if err := b.Use(plugin.Definition{ID: "x", Decide: func(*config.Config) (plugin.Spec, error) { return spec, nil }}); err != nil {
				t.Fatal(err)
			}
			r, err := b.Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := ErrContract
			if mode == "optional" {
				want = ErrConfig
			} // 初始化成功，但没有入口。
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
	if err := b.Remove("db"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Build(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if _, err := b.Build(t.Context()); !errors.Is(err, ErrState) {
		t.Fatal(err)
	}
	if _, err := New(Options{ShutdownTimeout: 100, StopReserve: 50, CloseReserve: 50}).Build(t.Context()); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}

func TestPlanExplainsDependenciesAndShutdown(t *testing.T) {
	worker := plugin.Fixed("job", plugin.Spec{Entry: plugin.Worker, Enabled: true, Requires: ports("data"), Optional: ports("log", "audit"), After: []string{"db"}, New: func() plugin.Unit { panic("dry run") }})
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

func TestRemovedPluginExplicitConfig(t *testing.T) {
	for _, tc := range []struct {
		body     string
		conflict bool
	}{{"demo: {enabled: true}", true}, {"demo: {enabled: false}", false}, {"{}", false}} {
		t.Run(tc.body, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yml")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			b := New(Options{ConfigPath: path})
			if err := b.Section(func() config.Section { return plugin.Settings[switchSettings]("demo", plugin.Role{Switch: "enabled"}) }); err != nil {
				t.Fatal(err)
			}
			d := plugin.Configured("sample", "demo", func(s *switchSettings) plugin.Spec { return plugin.Spec{Enabled: true, Fallback: !s.Enabled} })
			if err := b.Use(d); err != nil {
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
	logger := plugin.Fixed("logger", plugin.Value(plugin.Define[string]("log"), nil, func(context.Context, plugin.Scope) (string, error) { return "", cause }, nil))
	consumer := plugin.Fixed("job", plugin.Spec{Enabled: true, Optional: ports("log"), New: func() plugin.Unit { t.Error("consumer started"); return &testUnit{} }})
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
	key := plugin.Define[plugin.ContextBinder]("preset")
	original := def("target", nil, nil)
	original.Context = []plugin.Key[plugin.ContextBinder]{key}
	if err := b.Use(scoped, second, original); err != nil {
		t.Fatal(err)
	}
	for _, keys := range [][]plugin.Key[plugin.ContextBinder]{{key}, {key}, {}, nil} {
		d := def("target", nil, nil)
		d.Context = keys
		if err := b.Replace("target", d); err != nil {
			t.Fatal(err)
		}
		if len(b.defs[b.index("target")].Context) != len(keys) {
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
	fallback := plugin.Fixed("other", plugin.Spec{Enabled: true, Fallback: true, New: func() plugin.Unit { return &testUnit{} }})
	for _, tc := range []struct {
		name        string
		replacement plugin.Definition
		want        error
	}{
		{"inherit", def("other", nil, nil), nil},
		{"opt out", def("other", nil, nil).ActivatedBy(), ErrConfig},
		{"disabled", plugin.Fixed("other", plugin.Disabled("off")), ErrConfig},
		{"fallback", fallback, ErrConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := New(Options{ConfigPath: path})
			if err := b.Section(func() config.Section { return plugin.Settings[switchSettings]("demo", plugin.Role{Switch: "enabled"}) }); err != nil {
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

func TestEntryRegistrationIsPerPlugin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		worker plugin.Definition
	}{
		{"no-start", plugin.Fixed("empty", plugin.Spec{Enabled: true, Entry: plugin.Worker, New: func() plugin.Unit { return &plugin.Resource{} }})},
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
	out, mid, guard := plugin.Define[string]("out").Port(), plugin.Define[string]("mid").Port(), plugin.Define[string]("guard").Port()
	makeAdapter := func(id string, p plugin.Port, requires ...plugin.Port) plugin.Definition {
		return plugin.Fixed(id, plugin.Spec{Enabled: true, OnDemand: true, Provides: []plugin.Port{p}, Requires: requires, New: func() plugin.Unit { panic("dry run") }})
	}
	for _, present := range []bool{true, false} {
		b := New(Options{})
		job := plugin.Fixed("worker", plugin.Spec{Enabled: true, Entry: plugin.Worker, RunIfAvailable: []plugin.Port{guard}, Requires: []plugin.Port{out}, New: func() plugin.Unit { panic("dry run") }})
		if err := b.Use(makeAdapter("outer", out, mid), makeAdapter("inner", mid), job); err != nil {
			t.Fatal(err)
		}
		if present {
			if err := b.Use(def("guard", []plugin.Port{guard}, nil)); err != nil {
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
		} else if len(p.Steps) != 0 || len(p.Skipped) != 3 {
			t.Fatal(p)
		}
	}
}

func TestConditionalEntryChecksEveryCandidate(t *testing.T) {
	guard := plugin.Define[string]("guard").Port()
	other := plugin.Define[string]("other").Port()
	wrong := plugin.Define[int]("guard").Port()
	group := plugin.DefineGroup[string]("guard").Port()
	for _, tc := range []struct {
		name     string
		provided []plugin.Port
		onDemand bool
		want     error
	}{
		{"absent", ports("unrelated"), true, nil},
		{"matching adapter", []plugin.Port{guard}, true, nil},
		{"different type", []plugin.Port{wrong}, false, ErrConflict},
		{"different group", []plugin.Port{group}, true, ErrConflict},
		{"match cannot mask conflict", []plugin.Port{other, wrong}, true, ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := New(Options{})
			factory := func() plugin.Unit { panic("dry run") }
			worker := plugin.Fixed("job", plugin.Spec{
				Enabled: true, Entry: plugin.Worker, New: factory,
				RunIfAvailable: []plugin.Port{other, guard},
			})
			source := plugin.Fixed("source", plugin.Spec{
				Enabled: true, OnDemand: tc.onDemand, Provides: tc.provided, New: factory,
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
