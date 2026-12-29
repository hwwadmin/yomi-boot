package redisstreamplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

const Name = "redisstream"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".enabled=false")
		}
		return plugin.Spec{
			Enabled:  true,
			Requires: []plugin.Port{cache.Client.Port()},
			Provides: []plugin.Port{stream.Publish.Port(), stream.Consumers.Port()},
			New: func() plugin.Unit {
				return &streamUnit{config: c.ToConfig()}
			},
		}
	})
}

type streamUnit struct {
	config     redisstream.Config
	components *redisstream.Components
}

func (u *streamUnit) Init(ctx context.Context, s plugin.Scope) error {
	c, err := redisstream.NewComponents(ctx, u.config, plugin.MustGet(s, cache.Client))
	if err != nil {
		return err
	}
	u.components = c
	if err = plugin.Provide[redisstream.Sender](s, stream.Publish, struct{ redisstream.Sender }{c.Publisher}); err != nil {
		return err
	}
	return plugin.Provide[redisstream.Subscriptions](s, stream.Consumers, struct{ redisstream.Subscriptions }{c.Consumer})
}

func (u *streamUnit) Drain(ctx context.Context) error { return u.components.Publisher.Drain(ctx) }

func (u *streamUnit) Close(context.Context) error { return u.components.Close() }
