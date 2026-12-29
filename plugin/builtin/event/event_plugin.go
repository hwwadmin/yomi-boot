package eventplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/event"
	"github.com/hwwadmin/yomi-boot/component/common/roundrobin"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
	"github.com/hwwadmin/yomi-boot/plugin/contract/database"
	"github.com/hwwadmin/yomi-boot/plugin/contract/events"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ids"
)

const Name = "event"

func Definition() plugin.Definition {
	return plugin.Configured(Name, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.AnyEnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".inbox_enabled=false, event.outbox_enabled=false")
		}
		cfg := c.ToConfig()
		spec := plugin.Spec{
			Entry:    plugin.Worker,
			Enabled:  true,
			Requires: []plugin.Port{base.App.Port(), database.Primary.Port(), database.Tx.Port(), cache.Locks.Port(), ids.Primary.Port()},
			New:      func() plugin.Unit { return &unit{cfg: cfg} },
		}
		if cfg.OutboxEnabled {
			spec.Requires = append(spec.Requires, broker.Confirmed.Port())
			spec.Provides = append(spec.Provides, events.Publisher.Port())
		} else {
			spec.Optional = []plugin.Port{broker.Publish.Port()}
		}
		if cfg.InboxEnabled {
			spec.Requires = append(spec.Requires, cache.Service.Port())
			spec.Provides = append(spec.Provides, events.Receiver.Port())
		}
		return spec
	})
}

type unit struct {
	cfg        event.Config
	components *event.Components
}

func (u *unit) Init(_ context.Context, s plugin.Scope) error {
	src := plugin.MustGet(s, database.Primary)
	deps := event.Deps{
		DB: src.Root, DbType: src.Dialect,
		TxExecutor:      plugin.MustGet(s, database.Tx),
		IDGenerator:     plugin.MustGet(s, ids.Primary),
		DistLockFactory: plugin.MustGet(s, cache.Locks),
		AppName:         plugin.MustGet(s, base.App).Name(),
	}
	if u.cfg.OutboxEnabled {
		deps.KafkaPublisher = plugin.MustGet(s, broker.Confirmed)
	} else {
		pub, _, err := plugin.Find(s, broker.Publish)
		if err != nil {
			return err
		}
		deps.KafkaPublisher = pub
	}
	if u.cfg.InboxEnabled {
		deps.Redis = plugin.MustGet(s, cache.Service)
	}
	components, err := event.NewComponents(deps, u.cfg)
	if err != nil {
		return err
	}
	u.components = components
	if u.cfg.OutboxEnabled {
		if err = plugin.Provide(s, events.Publisher, components.Publisher); err != nil {
			return err
		}
	}
	if u.cfg.InboxEnabled {
		return plugin.Provide(s, events.Receiver, components.Receiver)
	}
	return nil
}

func (u *unit) Start(_ context.Context, g plugin.Tasks) error {
	return u.components.Prepare(g.Active(), roundrobin.Managed(g))
}
func (u *unit) Drain(context.Context) error { u.components.Drain(); return nil }
func (u *unit) Close(context.Context) error {
	if u.components == nil {
		return nil
	}
	return u.components.Close()
}
