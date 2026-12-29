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
// 每个插件阶段只记录一次结果，包含该阶段的契约校验，失败计数为 0 或 1。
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
	scalar("app_admitting", "gauge", flag(s.Admitting))
	scalar("shutdown_duration_seconds", "gauge", s.Shutdown.Elapsed.Seconds())
	scalar("shutdown_remaining_seconds", "gauge", s.Shutdown.Remaining.Seconds())
	line("# TYPE shutdown_stage_duration_seconds gauge")
	for _, v := range s.Shutdown.Stages {
		line("shutdown_stage_duration_seconds{stage=%q} %g", v.Stage, v.Elapsed.Seconds())
	}
	line("# TYPE shutdown_stage_remaining_seconds gauge")
	for _, v := range s.Shutdown.Stages {
		line("shutdown_stage_remaining_seconds{stage=%q} %g", v.Stage, v.Remaining.Seconds())
	}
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
		if h, ok := s.Health[id]; ok && (!h.ProbeRunning || !h.CheckedAt.IsZero()) {
			line("plugin_healthy{plugin=%q} %d", id, flag(h.Healthy))
		}
	}
	line("# TYPE plugin_probe_running gauge")
	for _, id := range ids {
		if h, ok := s.Health[id]; ok {
			line("plugin_probe_running{plugin=%q} %d", id, flag(h.ProbeRunning))
		}
	}
	line("# TYPE plugin_probe_unfinished gauge")
	for _, id := range ids {
		if h, ok := s.Health[id]; ok {
			line("plugin_probe_unfinished{plugin=%q} %d", id, flag(h.ProbeUnfinished))
		}
	}
	line("# TYPE plugin_probe_timeouts_total counter")
	for _, id := range ids {
		if h, ok := s.Health[id]; ok {
			line("plugin_probe_timeouts_total{plugin=%q} %d", id, h.ProbeTimeouts)
		}
	}
	line("# TYPE plugin_health_changed_timestamp_seconds gauge")
	for _, id := range ids {
		if changed := s.Health[id].ChangedAt; !changed.IsZero() {
			line("plugin_health_changed_timestamp_seconds{plugin=%q} %d", id, changed.Unix())
		}
	}
	line("# TYPE plugin_last_healthy_timestamp_seconds gauge")
	for _, id := range ids {
		if last := s.Health[id].LastHealthyAt; !last.IsZero() {
			line("plugin_last_healthy_timestamp_seconds{plugin=%q} %d", id, last.Unix())
		}
	}
	line("# TYPE plugin_resource_state gauge")
	for _, id := range ids {
		if state := s.Resources[id]; state != "" {
			line("plugin_resource_state{plugin=%q,state=%q} 1", id, state)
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

	line("# TYPE plugin_phase_recovered_total counter")
	for _, p := range s.History {
		line("plugin_phase_recovered_total{plugin=%q,phase=%q} %d", p.PluginID, p.Phase, flag(p.Recovered))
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
