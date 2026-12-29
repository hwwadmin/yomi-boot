package appctxplugin

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
)

const Name = "app"

// 标准预设仍使用进程级时区、日志和编码器，不能并发驱动两个实例。
var acquired atomic.Bool

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		cfg := c.ToConfig()
		return plugin.Value(base.App, nil, func(context.Context, plugin.Scope) (appctx.AppCtx, error) {
			if !acquired.CompareAndSwap(false, true) {
				return nil, errors.New("app: 已有进程级应用在运行")
			}
			if err := appctx.LockTimezone(cfg.Timezone); err != nil {
				acquired.Store(false)
				return nil, err
			}
			return appctx.NewAppCtx(cfg.Name, cfg.Env, cfg.Version), nil
		}, func(context.Context, appctx.AppCtx) error { acquired.Store(false); return nil })
	})
}
