package loggerplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/masking"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
)

const Name = "logger"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		return plugin.Spec{
			Enabled:  true,
			Requires: []plugin.Port{base.App.Port(), base.Masking.Port()},
			New: func() plugin.Unit {
				r := &plugin.Resource{}
				r.Open = func(_ context.Context, s plugin.Scope) error {
					info := plugin.MustGet(s, base.App)
					mask := plugin.MustGet(s, base.Masking)
					cleanup, err := logger.InitLogger(info.Name(), info.Env(), c.ToConfig(), mask)
					if err != nil {
						return err
					}
					previous := masking.Current()
					masking.SetDefault(mask)
					r.Release = func(context.Context) error { defer masking.SetDefault(previous); return cleanup() }
					logger.InfoWithoutCtx("脱敏策略已注册", "strategies", masking.RegisteredStrategies())
					return nil
				}
				return r
			},
		}
	})
}
