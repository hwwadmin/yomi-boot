package appctxplugin

import (
	"context"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
)

const (
	Name         = "app"
	LocationName = "timezone"
)

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		cfg := c.ToConfig()
		return plugin.Value(base.App, nil, func(context.Context, plugin.Scope) (appctx.AppCtx, error) {
			return appctx.NewAppCtx(cfg.Name, cfg.Env, cfg.Version), nil
		}, nil)
	})
}

func LocationDefinition() plugin.Definition {
	return plugin.Configured(LocationName, SectionKey, func(c *BootConfig) plugin.Spec {
		return plugin.Value(base.Location, nil, func(context.Context, plugin.Scope) (*time.Location, error) {
			return appctx.LoadTimezone(c.ToConfig().Timezone)
		}, nil)
	}).ActivatedBy()
}
