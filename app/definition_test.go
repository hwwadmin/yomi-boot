package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func TestConfiguredRequiresExplicitOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("demo: {enabled: true}"), 0o600); err != nil {
		t.Fatal(err)
	}
	selectSpec := func(c *switchSettings) plugin.Spec {
		if !c.Enabled {
			return plugin.Disabled("off")
		}
		return plugin.Spec{Mode: plugin.ModeEnabled, New: func() plugin.Unit { panic("dry run") }}
	}
	reader := plugin.Configured("reader", "demo", selectSpec)
	owner := plugin.Configured("service", "demo", selectSpec).ActivatedBy("demo.enabled")
	for _, present := range []bool{false, true} {
		b := New(Options{ConfigPath: path})
		if err := b.Section(switchSection); err != nil {
			t.Fatal(err)
		}
		if err := b.Use(reader, owner); err != nil {
			t.Fatal(err)
		}
		if !present {
			if err := b.Remove(owner.ID); err != nil {
				t.Fatal(err)
			}
		}
		r, err := b.Build(t.Context())
		if !present {
			if !errors.Is(err, ErrConfig) {
				t.Fatalf("reader silently satisfied demo.enabled: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		steps := r.Plan().Steps
		if len(steps) != 2 || len(steps[0].ActivationKeys) != 0 || len(steps[0].ActivatedBy) != 0 ||
			!slices.Equal(steps[1].ActivatedBy, []string{"demo.enabled"}) {
			t.Fatalf("unexpected activation: %+v", steps)
		}
	}
}

func TestModeAndAdvancedValidation(t *testing.T) {
	factory := func() plugin.Unit { panic("dry run") }
	output := ports("resource")
	for _, tc := range []struct {
		name string
		spec plugin.Spec
		want error
	}{
		{"unknown mode", plugin.Spec{Mode: 255, New: factory}, ErrDefinition},
		{"adapter without output", plugin.Spec{Mode: plugin.ModeOnDemand, New: factory}, ErrDefinition},
		{"adapter entry", plugin.Spec{Mode: plugin.ModeOnDemand, Entry: plugin.Worker, Provides: output, New: factory}, ErrDefinition},
		{"conditional provider", plugin.Spec{
			Mode: plugin.ModeEnabled, Entry: plugin.Worker, Provides: output, New: factory,
			Advanced: plugin.AdvancedOptions{RunIfAvailable: ports("guard")},
		}, ErrDefinition},
		{"negative block", plugin.Spec{Mode: plugin.ModeEnabled, New: factory, Advanced: plugin.AdvancedOptions{IntakeBlock: -1}}, ErrConfig},
		{"block at stop deadline", plugin.Spec{Mode: plugin.ModeEnabled, New: factory, Advanced: plugin.AdvancedOptions{IntakeBlock: 6 * time.Second}}, ErrConfig},
		{"block within deadline", plugin.Spec{Mode: plugin.ModeEnabled, New: factory, Advanced: plugin.AdvancedOptions{IntakeBlock: 6*time.Second - 1}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := New(Options{ShutdownTimeout: 8 * time.Second})
			if err := b.Use(plugin.Fixed("test", tc.spec)); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Build(t.Context()); !errors.Is(err, tc.want) {
				t.Fatalf("Build = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestOptionalBinderSelectsAdapterAndReachesWorker(t *testing.T) {
	key := capability.Define[capability.ContextBinder]("binder")
	adapter := plugin.Value(key, nil, func(context.Context, plugin.Scope) (capability.ContextBinder, error) {
		return &contextSource{}, nil
	}, nil)
	adapter.Mode = plugin.ModeOnDemand
	var r *Runtime
	worker := plugin.Job("reader", nil, func(plugin.Scope) plugin.StartFunc {
		return func(ctx context.Context, tasks plugin.Tasks) error {
			if ctx.Value(boundKey{}) != "inherited" {
				return errors.New("missing binder in start")
			}
			return tasks.Loop("once", func(work plugin.Work) error {
				if work.Active.Value(boundKey{}) != "inherited" || work.Intake.Value(boundKey{}) != "inherited" {
					return errors.New("missing binder in task")
				}
				r.RequestStop(nil)
				return nil
			})
		}
	}).WithOptional(key.Port(), key.Port())
	r = build(t, Options{}, worker, plugin.Fixed("adapter", adapter))
	steps := r.Plan().Steps
	if len(steps) != 2 || !steps[0].OnDemand || !slices.Equal(steps[0].RequestedBy, []string{"reader"}) ||
		!slices.Equal(steps[1].Optional, []string{"binder"}) {
		t.Fatal(steps)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("worker did not request shutdown")
	}
}
