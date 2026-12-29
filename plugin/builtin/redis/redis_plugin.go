package redisplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
)

const Name = "redis"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".enabled=false")
		}
		cfg := c.ToConfig()
		return plugin.Spec{
			Enabled:  true,
			Provides: []plugin.Port{cache.Client.Port(), cache.Service.Port(), cache.Locks.Port()},
			New: func() plugin.Unit {
				r := &plugin.Resource{}
				r.Open = func(ctx context.Context, s plugin.Scope) error {
					client, err := redis.NewClient(ctx, cfg)
					if err != nil {
						return err
					}
					r.Release = func(context.Context) error { return client.Close() }
					locks, err := distlock.NewFactory(client)
					if err != nil {
						return err
					}
					if err = plugin.Provide(s, cache.Client, client); err != nil {
						return err
					}
					var service redis.RedisService = redis.NewRedisHelper(client, redis.WithCommandTimeout(cfg.CommandTimeout()))
					if err = plugin.Provide(s, cache.Service, service); err != nil {
						return err
					}
					return plugin.Provide(s, cache.Locks, locks)
				}
				return r
			},
		}
	})
}
