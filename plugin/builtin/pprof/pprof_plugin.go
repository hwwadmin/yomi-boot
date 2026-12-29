package pprofplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/pprof"
	"github.com/hwwadmin/yomi-boot/plugin"
)

const Name = "pprof"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".enabled=false")
		}
		return plugin.Spec{
			Entry:   plugin.Listener,
			Enabled: true,
			New:     func() plugin.Unit { return &unit{cfg: c.ToConfig()} },
		}
	})
}

type unit struct {
	cfg    pprof.Config
	server *pprof.Server
}

func (u *unit) Init(context.Context, plugin.Scope) error { return nil }
func (u *unit) Start(ctx context.Context, g plugin.Tasks) error {
	srv, err := pprof.Listen(ctx, u.cfg)
	if err != nil {
		return err
	}
	u.server = srv
	return g.Serve("pprof", func(plugin.Work) error { return srv.Serve() })
}

func (u *unit) Stop(ctx context.Context) error {
	if u.server == nil {
		return nil
	}
	return u.server.Stop(ctx)
}

func (u *unit) Close(context.Context) error {
	if u.server == nil {
		return nil
	}
	return u.server.Close()
}
