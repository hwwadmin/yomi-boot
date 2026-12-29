package pprofplugin_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/plugin"
	eventplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/event"
	pprofplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/pprof"
)

func TestDiagnosticListenerDoesNotReplaceWorker(t *testing.T) {
	for _, withWorker := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "app.yml")
		if err := os.WriteFile(path, []byte("pprof: {enabled: true, addr: '127.0.0.1:0'}\nevent: {inbox_scheduler_enabled: true, inbox_replay: auto}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		b := app.New(app.Options{ConfigPath: path})
		if err := b.Section(pprofplugin.ConfigSection, eventplugin.ConfigSection); err != nil {
			t.Fatal(err)
		}
		if err := b.Use(pprofplugin.Definition(), eventplugin.SchedulerDefinition()); err != nil {
			t.Fatal(err)
		}
		var r *app.Runtime
		var running bool
		if withWorker {
			job := plugin.Job("work", nil, func(plugin.Scope) plugin.StartFunc {
				return func(_ context.Context, g plugin.Tasks) error {
					return g.Loop("once", func(plugin.Work) error {
						s := r.Snapshot()
						running = s.Ready && s.Tasks[pprofplugin.Name] == 1
						r.RequestStop(nil)
						return nil
					})
				}
			})
			if err := b.Use(job); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		r, err = b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if skip := r.Plan().Skipped; len(skip) != 1 || skip[0].ID != eventplugin.SchedulerName {
			t.Fatal(skip)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err = r.Run(ctx)
		cancel()
		s := r.Snapshot()
		if !withWorker {
			if !errors.Is(err, app.ErrConfig) || s.Resources[pprofplugin.Name] != app.NotAcquired {
				t.Fatalf("diagnostic-only runtime: %v, %+v", err, s)
			}
		} else if err != nil || !running || s.Resources[pprofplugin.Name] != app.Released || s.Tasks[pprofplugin.Name] != 0 {
			t.Fatalf("worker and pprof: %v, %+v", err, s)
		}
	}
}
