package redisratelimitplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/redisratelimit"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ratelimit"
)

const Name = "redisratelimit"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			noop := plugin.Value(ratelimit.Limit, nil, func(context.Context, plugin.Scope) (redisratelimit.LimitService, error) {
				return redisratelimit.NewNoop(), nil
			}, nil)
			noop.Fallback = true
			return noop
		}
		return plugin.Spec{
			Enabled:  true,
			Requires: []plugin.Port{cache.Service.Port()},
			Provides: []plugin.Port{ratelimit.Limit.Port(), ratelimit.Enforced.Port()},
			New: func() plugin.Unit {
				return &plugin.Resource{Open: func(_ context.Context, s plugin.Scope) error {
					service := redisratelimit.New(plugin.MustGet(s, cache.Service), c.ToConfig())
					if err := plugin.Provide(s, ratelimit.Limit, service); err != nil {
						return err
					}
					return plugin.Provide(s, ratelimit.Enforced, service)
				}}
			},
		}
	})
}
