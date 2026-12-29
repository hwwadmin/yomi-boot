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

func configured(id string, provides plugin.Port, create func(redisstream.Config) plugin.Unit) plugin.Definition {
	return plugin.Configured(id, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".enabled=false")
		}
		cfg := c.ToConfig()
		spec := plugin.Spec{
			Enabled:  true,
			Requires: []plugin.Port{cache.Client.Port()},
			Provides: []plugin.Port{provides},
			New:      func() plugin.Unit { return create(cfg) },
		}
		if id == ConsumerName {
			spec.IntakeBlock = time.Duration(cfg.BlockMS) * time.Millisecond
		}
		return spec
	})
}

func PublisherDefinition() plugin.Definition {
	return configured(PublisherName, stream.Publish.Port(), func(cfg redisstream.Config) plugin.Unit {
		return &publisherUnit{config: cfg}
	})
}

func ConsumerDefinition() plugin.Definition {
	return configured(ConsumerName, stream.Consumers.Port(), func(cfg redisstream.Config) plugin.Unit {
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
	})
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
