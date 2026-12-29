package httprecordplugin

import (
	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/core/config"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/records"
)

// SectionKey YAML 根 key
const SectionKey = "http_record"

// ConsumerBootConfig 表示 HTTP 访问记录消费者的 YAML 绑定
type ConsumerBootConfig struct {
	StreamStart string `mapstructure:"stream_start"` // Redis Stream 首次建组默认从 0 开始，$ 只读新记录。
	Enabled     *bool  `mapstructure:"enabled"`      // Enabled 是否在本进程消费：kafka / redis_stream 生效，未配置默认 false；memory 恒消费
	GroupID     string `mapstructure:"group_id"`     // GroupID 是消费组标识（kafka / redis_stream）；未配置时按 app.name + "-httprecord" 派生
	MaxRetry    *int   `mapstructure:"max_retry"`    // MaxRetry 是 Kafka 消费同一消息的最大重试次数，超限后直接丢弃；nil 默认 3，0 表示不重试
}

// MemoryBootConfig 表示进程内内存队列的 YAML 绑定
type MemoryBootConfig struct {
	QueueSize int `mapstructure:"queue_size"` // QueueSize 是内存队列缓冲容量
	Workers   int `mapstructure:"workers"`    // Workers 是内存消费协程数（provider=memory 时生效）
}

// BootConfig 表示 http_record 配置段的 YAML 绑定
type BootConfig struct {
	Enabled             *bool              `mapstructure:"enabled"`                // Enabled 是否启用 HTTP 访问记录，未配置默认 false
	Provider            string             `mapstructure:"provider"`               // Provider 是实现提供商：kafka、memory 或 redis_stream
	KafkaTopic          string             `mapstructure:"kafka_topic"`            // KafkaTopic 是 Kafka 发布/订阅主题
	Stream              string             `mapstructure:"stream"`                 // Stream 是 Redis Stream 逻辑名（provider=redis_stream）
	SkipPaths           []string           `mapstructure:"skip_paths"`             // SkipPaths 是不进行记录采集的接口路径列表
	MaxRequestBodySize  *int               `mapstructure:"max_request_body_size"`  // MaxRequestBodySize 是请求体记录最大字节数；nil 默认 1MB，必须为正数
	MaxResponseBodySize *int               `mapstructure:"max_response_body_size"` // MaxResponseBodySize 是响应体记录最大字节数；nil 默认 1MB，必须为正数
	RecordRequestBody   bool               `mapstructure:"record_request_body"`    // RecordRequestBody 是否记录请求体
	RecordResponseBody  bool               `mapstructure:"record_response_body"`   // RecordResponseBody 是否记录响应体
	MaskSensitive       *bool              `mapstructure:"mask_sensitive"`         // MaskSensitive 记录内容是否经统一脱敏服务；nil 默认 true，规则见 masking 段
	Memory              MemoryBootConfig   `mapstructure:"memory"`                 // Memory 是内存队列配置（provider=memory）
	Consumer            ConsumerBootConfig `mapstructure:"consumer"`               // Consumer 是消费者配置（kafka / redis_stream 生效）
}

// EnabledOrDefault 返回是否启用 HTTP 访问记录，未配置默认 false
func (c BootConfig) EnabledOrDefault() bool {
	return c.Enabled != nil && *c.Enabled
}

// MaskSensitiveOrDefault 返回记录内容是否脱敏，未配置默认 true
func (c BootConfig) MaskSensitiveOrDefault() bool {
	if c.MaskSensitive == nil {
		return true
	}
	return *c.MaskSensitive
}

// ToConfig 转换为运行时配置
func (c BootConfig) ToConfig() httprecord.Config {
	return httprecord.Config{
		MiddlewareEnabled:   c.EnabledOrDefault(),
		Provider:            c.Provider,
		KafkaTopic:          c.KafkaTopic,
		Stream:              c.Stream,
		SkipPaths:           c.SkipPaths,
		MaxRequestBodySize:  c.MaxRequestBodySize,
		MaxResponseBodySize: c.MaxResponseBodySize,
		RecordRequestBody:   c.RecordRequestBody,
		RecordResponseBody:  c.RecordResponseBody,
		MaskSensitive:       c.MaskSensitiveOrDefault(),
		Memory: httprecord.MemoryConfig{
			QueueSize: c.Memory.QueueSize,
			Workers:   c.Memory.Workers,
		},
		Consumer: httprecord.ConsumerConfig{
			StreamStart: c.Consumer.StreamStart,
			Enabled:     c.Consumer.Enabled,
			GroupID:     c.Consumer.GroupID,
			MaxRetry:    c.Consumer.MaxRetry,
		},
	}
}

// Validate 校验 http_record 配置段语义（仅 enabled=true 时校验）
func (c BootConfig) Validate() error {
	if !c.EnabledOrDefault() {
		return nil
	}
	if err := c.ToConfig().Validate(); err != nil {
		return errors.Wrap(err, "%s", SectionKey)
	}
	return nil
}

// ConfigSection 返回 http_record 配置段
func ConfigSection() config.Section {
	return plugin.Settings[BootConfig](SectionKey, plugin.Role{Switch: "enabled", Provides: []plugin.Port{records.Service.Port()}})
}
