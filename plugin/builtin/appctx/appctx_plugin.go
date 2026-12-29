package appctxplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
)

const Name = "app"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		cfg := c.ToConfig()
		return plugin.Spec{
			Enabled:  true,
			Provides: []plugin.Port{base.App.Port(), base.Location.Port()},
			New: func() plugin.Unit {
				return &plugin.Resource{Open: func(_ context.Context, s plugin.Scope) error {
					loc, err := appctx.LoadTimezone(cfg.Timezone)
					if err != nil {
						return err
					}
					if err = plugin.Provide(s, base.Location, loc); err != nil {
						return err
					}
					return plugin.Provide[appctx.AppCtx](s, base.App, appctx.NewAppCtx(cfg.Name, cfg.Env, cfg.Version))
				}}
			},
		}
	})
}
