package tokenplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/token"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
	"github.com/hwwadmin/yomi-boot/plugin/contract/tokens"
)

const Name = "token"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".enabled=false")
		}
		needs := []plugin.Port{cache.Service.Port(), cache.Locks.Port()}
		return plugin.Value(tokens.Service, needs, func(_ context.Context, s plugin.Scope) (token.TokenService, error) {
			store := token.NewRedisStore(plugin.MustGet(s, cache.Service))
			return token.NewService(token.NewUUIDGenerator(), store, c.ToConfig(), plugin.MustGet(s, cache.Locks)), nil
		}, nil)
	})
}
