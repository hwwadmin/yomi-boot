package base

import (
	"context"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/logger"
	"github.com/hwwadmin/yomi-boot/masking"
	"github.com/hwwadmin/yomi-boot/plugin"
)

const LogName = "logger"

func LogDefinition() plugin.Definition {
	return plugin.Configured(LogName, LogSectionKey, func(c *LogConfig) plugin.Spec {
		return plugin.Spec{
			Mode:     plugin.ModeEnabled,
			Requires: []capability.Port{App.Port(), Location.Port(), Masking.Port()},
			Provides: []capability.Port{Log.Port()},
			New:      func() plugin.Unit { return &logUnit{cfg: c.ToConfig()} },
		}
	})
}

type logUnit struct {
	cfg logger.Config
	log *logger.Logger
}

func (u *logUnit) Init(ctx context.Context, s plugin.Scope) error {
	info := plugin.MustGet(s, App)
	u.cfg.Timezone = plugin.MustGet(s, Location).String()
	log, err := logger.New(info.Name(), info.Env(), u.cfg, plugin.MustGet(s, Masking))
	if err != nil {
		return err
	}
	u.log = log
	logger.Info(log.BindContext(ctx), "脱敏策略已注册", "strategies", masking.RegisteredStrategies())
	return plugin.Provide[capability.ContextBinder](s, Log, log)
}

func (u *logUnit) Close(context.Context) error {
	if u.log == nil {
		return nil
	}
	return u.log.Close()
}
