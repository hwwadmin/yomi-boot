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
			Requires: []plugin.Port{base.App.Port(), base.Location.Port(), base.Masking.Port()},
			Provides: []plugin.Port{base.Log.Port()},
			New:      func() plugin.Unit { return &unit{cfg: c.ToConfig()} },
		}
	})
}

type unit struct {
	cfg logger.Config
	log *logger.Logger
}

func (u *unit) Init(ctx context.Context, s plugin.Scope) error {
	info := plugin.MustGet(s, base.App)
	u.cfg.Timezone = plugin.MustGet(s, base.Location).String()
	log, err := logger.New(info.Name(), info.Env(), u.cfg, plugin.MustGet(s, base.Masking))
	if err != nil {
		return err
	}
	u.log = log
	logger.Info(log.BindContext(ctx), "脱敏策略已注册", "strategies", masking.RegisteredStrategies())
	return plugin.Provide(s, base.Log, log)
}

func (u *unit) BindContext(ctx context.Context) context.Context { return u.log.BindContext(ctx) }
func (u *unit) Close(context.Context) error {
	if u.log == nil {
		return nil
	}
	return u.log.Close()
}
