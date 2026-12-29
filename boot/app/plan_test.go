package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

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
	for _, tc := range []struct {
		name string
		defs []plugin.Definition
		want error
	}{
		{"duplicate", []plugin.Definition{def("a", nil, nil), def("a", nil, nil)}, ErrDefinition},
		{"missing", []plugin.Definition{def("a", nil, ports("b"))}, ErrMissing},
		{"disabled", []plugin.Definition{def("a", nil, ports("b")), plugin.Fixed("b", plugin.Disabled("off"))}, ErrMissing},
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
