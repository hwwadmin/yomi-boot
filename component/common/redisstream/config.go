// Package redisstream 提供基于 Redis Stream 的消息发布与消费组封装。
//
// 本包独立于 kafka 与 RedisService：仅依赖 go-redis 的 *redis.Client，
// 由业务按需启用，不作为统一消息门面。
//
// 默认不按长度裁剪，需监控积压并按所有消费组进度清理。显式设置正数 default_maxlen
// 会连同未读、待确认消息一起淘汰，不能保证至少一次投递。
// 消息保留期间，HandleRetry 未 XACK 的消息
// 会留在 PEL，空闲超过 claim_min_idle 后可被同组其它实例 XAUTOCLAIM 再次投递，
// 从而出现并发或重复处理。业务 Handler 必须自行保证幂等。
//
// 消费契约：每条投递只调用一次 Handler；是否当场重试或阻塞由业务在 Handler 内自行决定。
// HandleRetry 表示不 XACK、留在 PEL 并继续拉取后续消息，再投递依赖 XAUTOCLAIM。
// 收尾使用 Redis 脚本核对 XPENDING 的消费者和投递次数。死信流和源流须在同一实例上，
// HandleDead 在同一脚本内写入死信并确认原消息。消费者需要 EVALSHA、EVAL 和 XPENDING 权限。
// 同一消费者在批次收尾后再认领。运行中丢失消费组时从最早保留记录重建，可能重放已处理消息。
//
// @author zwei
package redisstream

import (
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
)

// 默认运行参数
const (
	defaultBlockMS            = 2000
	defaultCount              = 16
	defaultClaimMinIdleMS     = 60000
	defaultClaimIntervalMS    = 30000
	defaultMaxLen             = 0
	defaultStopTimeoutMS      = 30000
	defaultPublishWorkerNum   = 4
	defaultPublishWorkerSize  = 256
	defaultPublishSendTimeout = 3 * time.Second
)

// PublishWorkerConfig 表示 Redis Stream 异步发布专用工作池配置
type PublishWorkerConfig struct {
	WorkNum              int // WorkNum 是并发 worker 数，0 表示使用默认值
	Size                 int // Size 是任务队列容量，0 表示使用默认值
	SubmitTimeoutSeconds int // SubmitTimeoutSeconds 是入队等待超时秒数。队列满时最多等待该时长，超时后本次发布失败，0 表示使用 worker 默认值
	SendTimeoutSeconds   int // SendTimeoutSeconds 是入队之后单次 XADD 的超时秒数，0 表示 3 秒
}

// Config 表示 Redis Stream 能力配置
type Config struct {
	KeyPrefix       string              // KeyPrefix 拼在逻辑 stream 名之前（直接拼接）；非空时建议以 ':' 结尾，如 "rs:" → "rs:orders"。生产环境应配置以满足《Redis设计规范》§3.2 的分层命名（如 "yomi:rs:"），未配置时 key 为裸逻辑名
	DefaultMaxLen   *int64              // nil 或 0 不裁剪。正数允许按长度淘汰未读及待重试消息。
	BlockMS         int                 // BlockMS 是 XREADGROUP 阻塞毫秒，0 表示使用默认值
	Count           int64               // Count 是单次拉取条数，0 表示使用默认值
	ClaimMinIdleMS  int                 // ClaimMinIdleMS 是 PEL 认领最小空闲毫秒，0 表示使用默认值；过小会加大多实例重复投递概率
	ClaimIntervalMS int                 // ClaimIntervalMS 是 PEL 回收周期毫秒，0 表示使用默认值
	StopTimeoutMS   int                 // StopTimeoutMS 是 Stop/Close 等待消费协程退出的超时毫秒，0 表示使用默认值
	PublishWorker   PublishWorkerConfig // PublishWorker 是异步发布工作池配置
}

// Validate 校验配置语义
func (c Config) Validate() error {
	if c.DefaultMaxLen != nil && *c.DefaultMaxLen < 0 {
		return errors.New("default_maxlen 不能小于 0")
	}
	if c.BlockMS < 0 {
		return errors.New("block_ms 不能小于 0")
	}
	if c.Count < 0 {
		return errors.New("count 不能小于 0")
	}
	if c.ClaimMinIdleMS < 0 {
		return errors.New("claim_min_idle_ms 不能小于 0")
	}
	if c.ClaimIntervalMS < 0 {
		return errors.New("claim_interval_ms 不能小于 0")
	}
	if c.StopTimeoutMS < 0 {
		return errors.New("stop_timeout_ms 不能小于 0")
	}
	if err := c.PublishWorker.Validate(); err != nil {
		return err
	}
	prefix := strings.TrimSpace(c.KeyPrefix)
	if prefix != "" && !strings.HasSuffix(prefix, ":") {
		logger.WarnWithoutCtx(
			"key_prefix 建议以 ':' 结尾，否则会与 stream 名直接粘连",
			"key_prefix", prefix,
		)
	}
	return nil
}

// Validate 校验 Redis Stream 异步发布工作池配置
func (c PublishWorkerConfig) Validate() error {
	if c.WorkNum < 0 {
		return errors.New("publish_worker.work_num 不能小于 0")
	}
	if c.Size < 0 {
		return errors.New("publish_worker.size 不能小于 0")
	}
	if c.SubmitTimeoutSeconds < 0 {
		return errors.New("publish_worker.submit_timeout_seconds 不能小于 0")
	}
	if c.SendTimeoutSeconds < 0 {
		return errors.New("publish_worker.send_timeout_seconds 不能小于 0")
	}
	return nil
}

// SendTimeout 返回入队之后单次 XADD 的超时；0 使用 3 秒
func (c PublishWorkerConfig) SendTimeout() time.Duration {
	if c.SendTimeoutSeconds <= 0 {
		return defaultPublishSendTimeout
	}
	return time.Duration(c.SendTimeoutSeconds) * time.Second
}

// KeyPrefixOrDefault 返回规范化后的 key 前缀（不做自动补 ':'，由配置自行带分隔符）
func (c Config) KeyPrefixOrDefault() string {
	return strings.TrimSpace(c.KeyPrefix)
}

// DefaultMaxLenOrDefault 返回发布和死信流的近似裁剪长度，默认不裁剪。
func (c Config) DefaultMaxLenOrDefault() int64 {
	if c.DefaultMaxLen == nil {
		return defaultMaxLen
	}
	return *c.DefaultMaxLen
}

// Block 返回 XREADGROUP 阻塞时长
func (c Config) Block() time.Duration {
	ms := c.BlockMS
	if ms <= 0 {
		ms = defaultBlockMS
	}
	return time.Duration(ms) * time.Millisecond
}

// CountOrDefault 返回单次拉取条数
func (c Config) CountOrDefault() int64 {
	if c.Count <= 0 {
		return defaultCount
	}
	return c.Count
}

// ClaimMinIdle 返回 PEL 认领最小空闲时长
func (c Config) ClaimMinIdle() time.Duration {
	ms := c.ClaimMinIdleMS
	if ms <= 0 {
		ms = defaultClaimMinIdleMS
	}
	return time.Duration(ms) * time.Millisecond
}

// ClaimInterval 返回 PEL 回收周期
func (c Config) ClaimInterval() time.Duration {
	ms := c.ClaimIntervalMS
	if ms <= 0 {
		ms = defaultClaimIntervalMS
	}
	return time.Duration(ms) * time.Millisecond
}

// StopTimeout 返回 Stop/Close 等待消费协程退出的超时
func (c Config) StopTimeout() time.Duration {
	ms := c.StopTimeoutMS
	if ms <= 0 {
		ms = defaultStopTimeoutMS
	}
	return time.Duration(ms) * time.Millisecond
}
