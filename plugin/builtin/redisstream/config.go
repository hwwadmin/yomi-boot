package redisstreamplugin

import (
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

// SectionKey YAML 根 key
const SectionKey = "redis_stream"

// PublishWorkerBootConfig 表示 Redis Stream 异步发布工作池的 YAML 绑定
type PublishWorkerBootConfig struct {
	WorkNum              int `mapstructure:"work_num"`               // WorkNum 是并发 worker 数，0 表示使用默认值
	Size                 int `mapstructure:"size"`                   // Size 是任务队列容量，0 表示使用默认值
	SubmitTimeoutSeconds int `mapstructure:"submit_timeout_seconds"` // SubmitTimeoutSeconds 是入队等待超时秒数。队列满时最多等待该时长，超时后本次发布失败，0 表示使用 worker 默认值
	SendTimeoutSeconds   int `mapstructure:"send_timeout_seconds"`   // SendTimeoutSeconds 是入队之后单次 XADD 的超时秒数，0 表示 3 秒
}

// BootConfig 表示 redis_stream 配置段的 YAML 绑定
type BootConfig struct {
	PublisherEnabled bool                    `mapstructure:"publisher_enabled"`
	ConsumerEnabled  bool                    `mapstructure:"consumer_enabled"`
	KeyPrefix        string                  `mapstructure:"key_prefix"`        // KeyPrefix 拼在逻辑 stream 名之前（直接拼接）；非空时建议以 ':' 结尾，如 "rs:" → "rs:orders"
	DefaultMaxLen    *int64                  `mapstructure:"default_maxlen"`    // 默认不裁剪。显式正数会淘汰未读及待确认消息。
	BlockMS          int                     `mapstructure:"block_ms"`          // BlockMS 是 XREADGROUP 阻塞毫秒，0 表示使用默认值
	Count            int64                   `mapstructure:"count"`             // Count 是单次拉取条数，0 表示使用默认值
	ClaimMinIdleMS   int                     `mapstructure:"claim_min_idle_ms"` // ClaimMinIdleMS 是 PEL 认领最小空闲毫秒，0 表示使用默认值；过小会加大多实例重复投递概率
	ClaimIntervalMS  int                     `mapstructure:"claim_interval_ms"` // ClaimIntervalMS 是 PEL 回收周期毫秒，0 表示使用默认值
	StopTimeoutMS    int                     `mapstructure:"stop_timeout_ms"`   // StopTimeoutMS 是 Stop/Close 等待消费协程退出的超时毫秒，0 表示使用默认值
	PublishWorker    PublishWorkerBootConfig `mapstructure:"publish_worker"`    // PublishWorker 是异步发布工作池配置
}

// ToConfig 转换为运行时配置
func (c BootConfig) ToConfig() redisstream.Config {
	return redisstream.Config{
		KeyPrefix:       c.KeyPrefix,
		DefaultMaxLen:   c.DefaultMaxLen,
		BlockMS:         c.BlockMS,
		Count:           c.Count,
		ClaimMinIdleMS:  c.ClaimMinIdleMS,
		ClaimIntervalMS: c.ClaimIntervalMS,
		StopTimeoutMS:   c.StopTimeoutMS,
		PublishWorker: redisstream.PublishWorkerConfig{
			WorkNum:              c.PublishWorker.WorkNum,
			Size:                 c.PublishWorker.Size,
			SubmitTimeoutSeconds: c.PublishWorker.SubmitTimeoutSeconds,
			SendTimeoutSeconds:   c.PublishWorker.SendTimeoutSeconds,
		},
	}
}

func (c BootConfig) publisherConfig() redisstream.Config {
	cfg := c.ToConfig()
	return redisstream.Config{KeyPrefix: cfg.KeyPrefix, DefaultMaxLen: cfg.DefaultMaxLen, PublishWorker: cfg.PublishWorker}
}

func (c BootConfig) consumerConfig() redisstream.Config {
	cfg := c.ToConfig()
	cfg.PublishWorker = redisstream.PublishWorkerConfig{}
	return cfg
}

// Validate 只校验当前进程启用角色需要的参数。
func (c BootConfig) Validate() error {
	if c.PublisherEnabled {
		if err := c.publisherConfig().Validate(); err != nil {
			return errors.Wrap(err, "%s.publisher", SectionKey)
		}
	}
	if c.ConsumerEnabled {
		if err := c.consumerConfig().Validate(); err != nil {
			return errors.Wrap(err, "%s.consumer", SectionKey)
		}
	}
	return nil
}

// ConfigSection 返回 redis_stream 配置段
func ConfigSection() config.Section {
	return plugin.SettingsFor(SectionKey, func(c BootConfig) []plugin.Role {
		var roles []plugin.Role
		if c.PublisherEnabled {
			roles = append(roles, plugin.Role{Switch: "publisher_enabled", Provides: []plugin.Port{stream.Publish.Port()}})
		}
		if c.ConsumerEnabled {
			roles = append(roles, plugin.Role{Switch: "consumer_enabled", Provides: []plugin.Port{stream.Consumers.Port()}})
		}
		return roles
	})
}
