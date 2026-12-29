// Package metrics 将生命周期快照写成 Prometheus 文本，不启动监听端口。
package metrics

import (
	"bufio"
	"fmt"
	"io"
	"slices"

	"github.com/hwwadmin/yomi-boot/boot/app"
)

// WritePrometheus 导出一个应用的状态。标签只取插件 ID、固定阶段名和固定类别。
// 每个钩子至多执行一次，持续时间为单次观测值，失败计数为 0 或 1。
func WritePrometheus(out io.Writer, s app.Snapshot) error {
	// bufio.Writer 保留首次写失败，统一从 Flush 返回。
	w := bufio.NewWriter(out)
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(w, format+"\n", args...) }
	scalar := func(name, kind string, value any) {
		line("# TYPE %s %s", name, kind)
		line("%s %v", name, value)
	}
	scalar("app_ready", "gauge", flag(s.Ready))
	scalar("app_degraded", "gauge", flag(s.Degraded))
	line("# TYPE app_inflight gauge")
	ids := make([]string, 0, len(s.Inflight))
	for id := range s.Inflight {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		line("app_inflight{plugin=%q} %d", id, s.Inflight[id])
	}
	line("# TYPE app_tasks gauge")
	for _, id := range ids {
		line("app_tasks{plugin=%q} %d", id, s.Tasks[id])
	}
	line("# TYPE plugin_healthy gauge")
	for _, id := range ids {
		if h, ok := s.Health[id]; ok {
			line("plugin_healthy{plugin=%q} %d", id, flag(h.Healthy))
		}
	}
	scalar("shutdown_unfinished_total", "counter", len(s.Busy))
	scalar("observer_dropped_total", "counter", s.DroppedEvents)
	line("# TYPE plugin_phase_duration_seconds gauge")
	for _, p := range s.History {
		line("plugin_phase_duration_seconds{plugin=%q,phase=%q} %g", p.PluginID, p.Phase, p.Duration.Seconds())
	}
	line("# TYPE plugin_phase_failures_total counter")
	for _, p := range s.History {
		line("plugin_phase_failures_total{plugin=%q,phase=%q} %d", p.PluginID, p.Phase, flag(p.Failed))
	}

	c := s.Components
	scalar("outbox_oldest_pending_seconds", "gauge", c.OutboxWait.Seconds())
	line("# TYPE consumer_retries_total counter")
	line(`consumer_retries_total{transport="kafka"} %d`, c.KafkaRetries)
	line(`consumer_retries_total{transport="redis_stream"} %d`, c.StreamRetries)
	line("# TYPE http_record_dropped_total counter")
	line(`http_record_dropped_total{reason="rejected"} %d`, c.RecordRejected)
	line(`http_record_dropped_total{reason="discarded"} %d`, c.RecordDiscarded)
	scalar("lock_losses_total", "counter", c.LockLosses)
	scalar("db_pool_wait_total", "counter", c.DBWaitCount)
	scalar("db_pool_wait_seconds_total", "counter", c.DBWaitTime.Seconds())
	return w.Flush()
}

func flag(value bool) int {
	if value {
		return 1
	}
	return 0
}
