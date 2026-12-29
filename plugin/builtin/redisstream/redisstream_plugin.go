package redisstreamplugin

import (
	"context"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

const (
	PublisherName = "redisstream-publisher"
	ConsumerName  = "redisstream-consumer"
)

func PublisherDefinition() plugin.Definition {
	return plugin.Configured(PublisherName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.PublisherEnabled {
			return plugin.Disabled("redis_stream.publisher_enabled=false")
		}
		cfg := c.publisherConfig()
		return plugin.Spec{
			Enabled: true, Requires: []plugin.Port{cache.Client.Port()}, Provides: []plugin.Port{stream.Publish.Port()},
			New: func() plugin.Unit { return &publisherUnit{config: cfg} },
		}
	}).ActivatedBy(SectionKey + ".publisher_enabled")
}

func ConsumerDefinition() plugin.Definition {
	return plugin.Configured(ConsumerName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.ConsumerEnabled {
			return plugin.Disabled("redis_stream.consumer_enabled=false")
		}
		cfg := c.consumerConfig()
		return plugin.Spec{
			Enabled: true, Requires: []plugin.Port{cache.Client.Port()}, Provides: []plugin.Port{stream.Consumers.Port()},
			IntakeBlock: time.Duration(cfg.BlockMS) * time.Millisecond,
			New:         func() plugin.Unit { return subscriptions(cfg) },
		}
	}).ActivatedBy(SectionKey + ".consumer_enabled")
}

func subscriptions(cfg redisstream.Config) plugin.Unit {
	r := &plugin.Resource{}
	r.Open = func(_ context.Context, s plugin.Scope) error {
		manager, err := redisstream.NewSubscriptions(cfg, plugin.MustGet(s, cache.Client))
		if err != nil {
			return err
		}
		r.Release = func(context.Context) error { return manager.Close() }
		return plugin.Provide[redisstream.Subscriptions](s, stream.Consumers, struct{ redisstream.Subscriptions }{manager})
	}
	return r
}

type publisherUnit struct {
	config redisstream.Config
	pub    redisstream.ManagedPublisher
}

func (u *publisherUnit) Init(ctx context.Context, s plugin.Scope) error {
	pub, err := redisstream.NewManagedPublisher(ctx, u.config, plugin.MustGet(s, cache.Client))
	if err != nil {
		return err
	}
	u.pub = pub
	return plugin.Provide[redisstream.Sender](s, stream.Publish, struct{ redisstream.Sender }{pub})
}

func (u *publisherUnit) Drain(ctx context.Context) error { return u.pub.Drain(ctx) }
func (u *publisherUnit) Close(context.Context) error {
	if u.pub == nil {
		return nil
	}
	return u.pub.Close()
}
