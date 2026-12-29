package eventplugin

import (
	"github.com/hwwadmin/yomi-boot/component/common/event"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/events"
)

// SectionKey YAML 根 key
const SectionKey = "event"

// BootConfig 表示 event 配置段的 YAML 绑定
type BootConfig struct {
	InboxReplay           event.ReplayPolicy `mapstructure:"inbox_replay"`
	PublisherEnabled      bool               `mapstructure:"publisher_enabled"`
	ReceiverEnabled       bool               `mapstructure:"receiver_enabled"`
	OutboxDispatchEnabled bool               `mapstructure:"outbox_dispatch_enabled"`
	InboxSchedulerEnabled bool               `mapstructure:"inbox_scheduler_enabled"`
	ServiceName           string             `mapstructure:"service_name"`          // ServiceName 是归属业务系统名称，未配置时使用 app.name
	FetchFrequencyMS      int                `mapstructure:"fetch_frequency_ms"`    // FetchFrequencyMS 是发件箱抓取频率（毫秒）
	FetchSize             int                `mapstructure:"fetch_size"`            // FetchSize 是单次抓取待发件箱事件数量
	SentThreadCount       int                `mapstructure:"sent_thread_count"`     // SentThreadCount 是发件箱 Kafka 发送工作池并发数
	FetchTimeoutMinutes   int                `mapstructure:"fetch_timeout_minutes"` // FetchTimeoutMinutes 是发件箱事件停留在 FETCHED 状态的最长分钟数；超过后重置为 PENDING 重新投递，未配置或 <=0 时默认 5 分钟

	// outbox DLQ
	OutboxDlqFrequencyMS int  `mapstructure:"outbox_dlq_frequency_ms"` // OutboxDlqFrequencyMS 是发件箱死信队列重试轮询频率（毫秒）
	OutboxDlqSize        int  `mapstructure:"outbox_dlq_size"`         // OutboxDlqSize 是单次抓取发件箱死信记录数量
	OutboxDlqMaxRetry    *int `mapstructure:"outbox_dlq_max_retry"`    // OutboxDlqMaxRetry 是发件箱死信队列最大重试次数，nil 默认 30，0 表示不重试

	// inbox DLQ
	InboxDlqMaxRetry    *int `mapstructure:"inbox_dlq_max_retry"`    // InboxDlqMaxRetry 是消费失败最大重试次数（不含首次处理），nil 默认 20，0 不重试，-1 无限；Receiver 独立管理重试，不受 Kafka MaxHandlerRetries 限制
	InboxDlqFrequencyMS int  `mapstructure:"inbox_dlq_frequency_ms"` // InboxDlqFrequencyMS 是收件箱死信后台重投频率（毫秒），未配置默认 30000
	InboxDlqSize        int  `mapstructure:"inbox_dlq_size"`         // InboxDlqSize 是收件箱死信单次重投数量，未配置默认 100

	// outbox cleanup
	OutboxCleanupEnabled     bool `mapstructure:"outbox_cleanup_enabled"`      // OutboxCleanupEnabled 是否启用发件箱过期数据清理，未配置默认 false
	OutboxRetentionDays      int  `mapstructure:"outbox_retention_days"`       // OutboxRetentionDays 是发送成功记录的保留天数，未配置默认 30
	OutboxCleanupFrequencyMS int  `mapstructure:"outbox_cleanup_frequency_ms"` // OutboxCleanupFrequencyMS 是发件箱清理频率（毫秒），未配置默认 3600000
	OutboxCleanupBatchSize   int  `mapstructure:"outbox_cleanup_batch_size"`   // OutboxCleanupBatchSize 是发件箱单批清理数量，未配置默认 500
	OutboxCleanupMaxBatches  int  `mapstructure:"outbox_cleanup_max_batches"`  // OutboxCleanupMaxBatches 是发件箱单轮最大清理批数，未配置默认 20

	// inbox cleanup
	InboxCleanupEnabled     bool `mapstructure:"inbox_cleanup_enabled"`      // InboxCleanupEnabled 是否启用收件箱过期数据清理，未配置默认 false
	InboxRetentionDays      int  `mapstructure:"inbox_retention_days"`       // InboxRetentionDays 是已消费记录的保留天数，未配置默认 30；必须大于 Kafka 保留期与最大消费滞后
	InboxCleanupFrequencyMS int  `mapstructure:"inbox_cleanup_frequency_ms"` // InboxCleanupFrequencyMS 是收件箱清理频率（毫秒），未配置默认 3600000
	InboxCleanupBatchSize   int  `mapstructure:"inbox_cleanup_batch_size"`   // InboxCleanupBatchSize 是收件箱单批清理数量，未配置默认 500
	InboxCleanupMaxBatches  int  `mapstructure:"inbox_cleanup_max_batches"`  // InboxCleanupMaxBatches 是收件箱单轮最大清理批数，未配置默认 20
}

// schedulerConfig 不把本地写入和消费角色隐式转换成后台任务。
func (c BootConfig) schedulerConfig() event.Config {
	cfg := c.ToConfig()
	cfg.OutboxEnabled = c.OutboxDispatchEnabled
	cfg.InboxEnabled = c.InboxSchedulerEnabled
	return cfg
}

// ToConfig 只投影已启用角色的参数。单独写入发件箱不依赖后台投递配置。
func (c BootConfig) ToConfig() event.Config {
	cfg := event.Config{
		ServiceName:   c.ServiceName,
		OutboxEnabled: c.PublisherEnabled || c.OutboxDispatchEnabled,
		InboxEnabled:  c.ReceiverEnabled || c.InboxSchedulerEnabled,
		InboxReplay:   c.InboxReplay,
	}
	if c.ReceiverEnabled {
		cfg.InboxDlqMaxRetry = c.InboxDlqMaxRetry
	}
	if c.OutboxDispatchEnabled {
		cfg.FetchFrequencyMS = c.FetchFrequencyMS
		cfg.FetchSize = c.FetchSize
		cfg.SentThreadCount = c.SentThreadCount
		cfg.FetchTimeoutMinutes = c.FetchTimeoutMinutes
		cfg.OutboxDlqFrequencyMS = c.OutboxDlqFrequencyMS
		cfg.OutboxDlqSize = c.OutboxDlqSize
		cfg.OutboxDlqMaxRetry = c.OutboxDlqMaxRetry
	}
	if c.InboxSchedulerEnabled && c.InboxReplay != event.ReplayOff {
		cfg.InboxDlqFrequencyMS = c.InboxDlqFrequencyMS
		cfg.InboxDlqSize = c.InboxDlqSize
	}
	if c.OutboxCleanupEnabled {
		cfg.OutboxCleanupEnabled = true
		cfg.OutboxRetentionDays = c.OutboxRetentionDays
		cfg.OutboxCleanupFrequencyMS = c.OutboxCleanupFrequencyMS
		cfg.OutboxCleanupBatchSize = c.OutboxCleanupBatchSize
		cfg.OutboxCleanupMaxBatches = c.OutboxCleanupMaxBatches
	}
	if c.InboxCleanupEnabled {
		cfg.InboxCleanupEnabled = true
		cfg.InboxRetentionDays = c.InboxRetentionDays
		cfg.InboxCleanupFrequencyMS = c.InboxCleanupFrequencyMS
		cfg.InboxCleanupBatchSize = c.InboxCleanupBatchSize
		cfg.InboxCleanupMaxBatches = c.InboxCleanupMaxBatches
	}
	return cfg
}

// Validate 校验 event 配置段语义（发布侧或消费侧启用时校验）
func (c BootConfig) Validate() error {
	if c.InboxSchedulerEnabled && !c.InboxCleanupEnabled && c.InboxReplay == event.ReplayOff {
		return errors.New("event.inbox_scheduler_enabled 需要启用清理或重投")
	}
	if !c.InboxSchedulerEnabled && c.InboxReplay == event.ReplayRequired {
		return errors.New("event.inbox_replay=required 需要 inbox_scheduler_enabled=true")
	}
	if !c.InboxSchedulerEnabled && c.InboxCleanupEnabled {
		return errors.New("event.inbox_cleanup_enabled 需要 inbox_scheduler_enabled=true")
	}
	if !c.OutboxDispatchEnabled && c.OutboxCleanupEnabled {
		return errors.New("event.outbox_cleanup_enabled 需要 outbox_dispatch_enabled=true")
	}
	if err := c.ToConfig().Validate(); err != nil {
		return errors.Wrap(err, "%s", SectionKey)
	}
	return nil
}

func (c BootConfig) replayGuard() []plugin.Port {
	if c.InboxSchedulerEnabled && !c.OutboxDispatchEnabled && !c.InboxCleanupEnabled && (c.InboxReplay == "" || c.InboxReplay == event.ReplayAuto) {
		return []plugin.Port{events.Confirmed.Port(), events.Transport.Port()}
	}
	return nil
}

// ConfigSection 返回 event 配置段
func ConfigSection() config.Section {
	return plugin.SettingsFor(SectionKey, func(c BootConfig) []plugin.Role {
		var roles []plugin.Role
		if c.PublisherEnabled {
			roles = append(roles, plugin.Role{Switch: "publisher_enabled", Provides: []plugin.Port{events.Publisher.Port()}})
		}
		if c.ReceiverEnabled {
			roles = append(roles, plugin.Role{Switch: "receiver_enabled", Provides: []plugin.Port{events.Receiver.Port()}})
		}
		if c.OutboxDispatchEnabled {
			roles = append(roles, plugin.Role{Switch: "outbox_dispatch_enabled", Entry: plugin.Worker})
		}
		if c.InboxSchedulerEnabled {
			roles = append(roles, plugin.Role{Switch: "inbox_scheduler_enabled", Entry: plugin.Worker, SkipIfMissing: c.replayGuard()})
		}
		return roles
	})
}
