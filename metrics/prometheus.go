// Package metrics 将生命周期快照写成 Prometheus 文本，不启动监听端口。
package metrics

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"

	"github.com/hwwadmin/yomi-boot/app"
)

var metricName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")

// WritePrometheus 导出一个应用的状态。标签只取资源 ID 和资源状态。
func WritePrometheus(out io.Writer, s app.Snapshot) error {
	// bufio.Writer 保留首次写失败，统一从 Flush 返回。
	w := bufio.NewWriter(out)
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(w, format+"\n", args...) }
	scalar := func(name, kind string, value any) {
		line("# TYPE %s %s", name, kind)
		line("%s %v", name, value)
	}
	scalar("app_ready", "gauge", flag(s.State == app.Running))
	scalar("shutdown_duration_seconds", "gauge", s.Shutdown.Elapsed.Seconds())
	scalar("shutdown_remaining_seconds", "gauge", s.Shutdown.Remaining.Seconds())
	ids := slices.Sorted(maps.Keys(s.Resources))
	line("# TYPE app_inflight gauge")
	for _, id := range ids {
		line("app_inflight{resource=%q} %d", id, s.Inflight[id])
	}
	line("# TYPE app_tasks gauge")
	for _, id := range ids {
		line("app_tasks{resource=%q} %d", id, s.Tasks[id])
	}
	line("# TYPE resource_state gauge")
	protected := 0
	for _, id := range ids {
		state := s.Resources[id]
		line("resource_state{resource=%q,state=%q} 1", id, state)
		if state == app.Protected {
			protected++
		}
	}
	scalar("shutdown_protected_resources", "gauge", protected)
	for _, name := range slices.Sorted(maps.Keys(s.Components)) {
		if !metricName.MatchString(name) {
			return fmt.Errorf("invalid extension metric name %q", name)
		}
		point := s.Components[name]
		kind := "gauge"
		if point.Counter {
			kind = "counter"
		}
		scalar("component_"+name, kind, point.Value)
	}
	return w.Flush()
}

func flag(value bool) int {
	if value {
		return 1
	}
	return 0
}
