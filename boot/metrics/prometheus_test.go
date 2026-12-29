package metrics

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
)

func TestPrometheus(t *testing.T) {
	var out strings.Builder
	err := WritePrometheus(&out, app.Snapshot{
		Degraded: true, Health: map[string]app.HealthStatus{"worker": {Err: errors.New("private details")}}, Tasks: map[string]int{"worker": 2},
		Components: app.ComponentStats{KafkaRetries: 3, DBWaitTime: time.Second, OutboxWait: time.Minute, LockLosses: 2},
		Inflight:   map[string]int{"http": 1, "worker": 0},
		History:    []app.PhaseResult{{PluginID: "db", Phase: "init", Duration: time.Millisecond, Failed: true}},
		Busy: []string{
			"db",
			"worker",
		}, Err: errors.New("private details"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`consumer_retries_total{transport="kafka"} 3`,
		"db_pool_wait_seconds_total 1",
		"outbox_oldest_pending_seconds 60",
		"lock_losses_total 2",
		"app_ready 0", "app_degraded 1", `plugin_healthy{plugin="worker"} 0`, `app_tasks{plugin="worker"} 2`,
		"shutdown_unfinished_total 2",
		`app_inflight{plugin="http"} 1`, `plugin_phase_duration_seconds{plugin="db",phase="init"} 0.001`, `plugin_phase_failures_total{plugin="db",phase="init"} 1`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s: %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "private details") {
		t.Fatal("exported diagnostic data")
	}
}

type brokenWriter struct{ err error }

func (w brokenWriter) Write([]byte) (int, error) { return 0, w.err }
func TestPrometheusReturnsWriteFailure(t *testing.T) {
	cause := errors.New("connection closed")
	if err := WritePrometheus(brokenWriter{cause}, app.Snapshot{}); !errors.Is(err, cause) {
		t.Fatal(err)
	}
}
