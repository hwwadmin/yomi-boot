package metrics

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/metrics/meter"
)

func TestPrometheus(t *testing.T) {
	var out strings.Builder
	err := WritePrometheus(&out, app.Snapshot{
		State: app.Stopped, Tasks: map[string]int{"worker": 2},
		Resources:  map[string]app.ResourceState{"db": app.Protected, "worker": app.Protected, "http": app.Released},
		Shutdown:   app.ShutdownStatus{Elapsed: time.Second},
		Components: meter.Snapshot{"retries_total": {Value: 3, Counter: true}, "queue_depth": {Value: 2}},
		Inflight:   map[string]int{"http": 1, "worker": 0},
		Err:        errors.New("private details"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# TYPE component_retries_total counter", "component_retries_total 3",
		"# TYPE component_queue_depth gauge", "component_queue_depth 2",
		"app_ready 0", `app_tasks{resource="worker"} 2`, `app_inflight{resource="http"} 1`,
		"shutdown_protected_resources 2", "shutdown_duration_seconds 1",
		`resource_state{resource="worker",state="protected"} 1`,
		`resource_state{resource="http",state="released"} 1`,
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

func TestReadyOnlyWhileRunning(t *testing.T) {
	for _, state := range []app.State{app.Created, app.Starting, app.Running, app.Stopping, app.Stopped} {
		var out strings.Builder
		if err := WritePrometheus(&out, app.Snapshot{State: state}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "app_ready 1") != (state == app.Running) {
			t.Fatal(state, out.String())
		}
	}
}

func TestExtensionMetricNames(t *testing.T) {
	var out strings.Builder
	err := WritePrometheus(&out, app.Snapshot{Components: meter.Snapshot{"ok\napp_ready": {Value: 1}}})
	if err == nil || strings.Contains(out.String(), "component_ok") {
		t.Fatal(err, out.String())
	}
}
