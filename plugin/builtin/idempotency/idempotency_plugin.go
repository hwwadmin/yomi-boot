package idempotencyplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/idempotency"
	"github.com/hwwadmin/yomi-boot/component/common/roundrobin"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
	"github.com/hwwadmin/yomi-boot/plugin/contract/database"
)

const Name = "idempotency"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".stale_cleaner_enabled=false")
		}
		return plugin.Spec{
			Entry:    plugin.Worker,
			Enabled:  true,
			Requires: []plugin.Port{base.App.Port(), database.Primary.Port(), cache.Locks.Port()},
			New: func() plugin.Unit {
				return &cleaner{cfg: c.ToConfig()}
			},
		}
	}).ActivatedBy(SectionKey + ".stale_cleaner_enabled")
}

type cleaner struct {
	cfg     idempotency.Config
	service *idempotency.StaleCleaner
	locks   distlock.DistLockFactory
}

func (u *cleaner) Init(_ context.Context, s plugin.Scope) error {
	info := plugin.MustGet(s, base.App)
	src := plugin.MustGet(s, database.Primary)
	u.locks = plugin.MustGet(s, cache.Locks)
	u.service = idempotency.NewStaleCleaner(idempotency.NewRepository(src.Root), idempotency.StaleCleanerConfigFrom(u.cfg, info.Name()))
	return nil
}

func (u *cleaner) Start(_ context.Context, g plugin.Tasks) error {
	return u.service.Schedule(roundrobin.Managed(g), u.locks)
}
func (u *cleaner) Close(context.Context) error { return nil }
