package boot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/plugin"
	eventplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/event"
	kafkaplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/kafka"
	redisstreamplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/redisstream"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

func TestRoleSwitchesIgnoreRegistrationHistory(t *testing.T) {
	for _, tc := range []struct {
		section   func() config.Section
		def       plugin.Definition
		yaml, key string
		outputs   []plugin.Port
		entry     plugin.EntryKind
	}{
		{eventplugin.ConfigSection, eventplugin.SchedulerDefinition(), "event: {inbox_scheduler_enabled: true, inbox_replay: required}", "event.inbox_scheduler_enabled", nil, plugin.Worker},
		{redisstreamplugin.ConfigSection, redisstreamplugin.PublisherDefinition(), "redis_stream: {publisher_enabled: true}", "redis_stream.publisher_enabled", []plugin.Port{stream.Publish.Port()}, ""},
		{kafkaplugin.ConfigSection, kafkaplugin.ConsumerDefinition(), `kafka: {consumer_enabled: true, brokers: ["127.0.0.1:9092"], dial_timeout_seconds: 3}`, "kafka.consumer_enabled", []plugin.Port{broker.Consumers.Port()}, ""},
	} {
		path := filepath.Join(t.TempDir(), "config.yml")
		if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"absent", "remove", "replace", "readd", "blank", "blank-readded", "wrong-type", "active"} {
			t.Run(tc.key+"/"+mode, func(t *testing.T) {
				b := app.New(app.Options{ConfigPath: path})
				must := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				must(b.Section(tc.section))
				id := tc.def.ID
				if mode != "absent" {
					must(b.Use(tc.def))
				}
				off := plugin.Fixed(id, plugin.Disabled("off"))
				switch mode {
				case "remove":
					must(b.Remove(id))
				case "replace":
					must(b.Replace(id, off))
				case "readd":
					must(b.Remove(id))
					must(b.Use(off))
				case "active", "blank", "blank-readded", "wrong-type":
					spec := plugin.Spec{Enabled: true, New: func() plugin.Unit { panic("dry run") }}
					if mode == "active" {
						spec.Provides, spec.Entry = tc.outputs, tc.entry
					}
					if mode == "wrong-type" {
						spec.Entry = plugin.Listener
						if len(tc.outputs) > 0 {
							spec.Provides = []plugin.Port{plugin.Define[int](tc.outputs[0].Name()).Port()}
						}
					}
					d := plugin.Fixed(id, spec)
					if mode == "blank-readded" {
						must(b.Remove(id))
						must(b.Use(d.ActivatedBy(tc.key)))
					} else {
						must(b.Replace(id, d))
					}
				}
				_, err := b.Build(t.Context())
				if mode == "active" {
					must(err)
					return
				}
				if !errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), tc.key) {
					t.Fatalf("Build = %v, want missing role for %s", err, tc.key)
				}
			})
		}
	}
}
