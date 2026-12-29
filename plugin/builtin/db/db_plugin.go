package dbplugin

import (
	"context"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/db"
	"github.com/hwwadmin/yomi-boot/internal/telemetry"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/database"
)

const DBName = "db"

func Definition() plugin.Definition {
	return plugin.Configured(DBName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".enabled=false")
		}
		return plugin.Spec{
			Enabled:  true,
			Provides: []plugin.Port{database.Primary.Port()},
			New: func() plugin.Unit {
				r := &plugin.MonitoredResource{}
				r.Open = func(ctx context.Context, s plugin.Scope) error {
					conn, err := db.Open(ctx, c.ToConfig())
					if err != nil {
						return err
					}
					r.Release = func(context.Context) error { return conn.Close() }
					pool, err := conn.GORM().DB()
					if err != nil {
						return err
					}
					r.Probe = pool.PingContext
					if meter := telemetry.From(ctx); meter != nil {
						meter.TrackPool(func() (int64, time.Duration) { stats := pool.Stats(); return stats.WaitCount, stats.WaitDuration })
					}
					return plugin.Provide(s, database.Primary, database.Source{Root: conn.GORM(), Dialect: conn.Type()})
				}
				return r
			},
		}
	})
}
