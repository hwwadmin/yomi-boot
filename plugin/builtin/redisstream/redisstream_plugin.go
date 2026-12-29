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
				r := &plugin.Resource{}
				r.Open = func(_ context.Context, s plugin.Scope) error {
					components, err := redisstream.NewComponents(c.ToConfig(), plugin.MustGet(s, cache.Client))
					if err != nil {
						return err
					}
					r.Release = func(context.Context) error { return components.Close() }
					if err = plugin.Provide(s, stream.Publish, components.Publisher); err != nil {
						return err
					}
					return plugin.Provide[redisstream.Subscriptions](s, stream.Consumers, components.Consumer)
				}
				return r
			},
		}
	})
}
