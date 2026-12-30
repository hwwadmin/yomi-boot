package base

import (
	"context"
	"time"

	"github.com/hwwadmin/yomi-boot/appctx"
	"github.com/hwwadmin/yomi-boot/plugin"
)

const (
	AppName      = "app"
	LocationName = "timezone"
)

func AppDefinition() plugin.Definition {
	return plugin.Configured(AppName, AppSectionKey, func(c *AppConfig) plugin.Spec {
		cfg := c.ToConfig()
		return plugin.Value(App, nil, func(context.Context, plugin.Scope) (appctx.AppCtx, error) {
			return appctx.NewAppCtx(cfg.Name, cfg.Env, cfg.Version), nil
		}, nil)
	})
}

func LocationDefinition() plugin.Definition {
	return plugin.Configured(LocationName, AppSectionKey, func(c *AppConfig) plugin.Spec {
		return plugin.Value(Location, nil, func(context.Context, plugin.Scope) (*time.Location, error) {
			return appctx.LoadTimezone(c.ToConfig().Timezone)
		}, nil)
	}).ActivatedBy()
}
