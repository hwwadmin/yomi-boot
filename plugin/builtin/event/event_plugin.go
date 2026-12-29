package eventplugin

import (
	"context"

	"github.com/hwwadmin/yomi-boot/component/common/event"
	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/component/common/roundrobin"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/cache"
	"github.com/hwwadmin/yomi-boot/plugin/contract/database"
	"github.com/hwwadmin/yomi-boot/plugin/contract/events"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ids"
)

const (
	PublisherName = "event-publisher"
	ReceiverName  = "event-receiver"
	SchedulerName = "event-scheduler"
)

func persistence() []plugin.Port {
	return []plugin.Port{base.App.Port(), database.Primary.Port(), database.Tx.Port(), ids.Primary.Port()}
}

func dependencies(s plugin.Scope) event.Deps {
	src := plugin.MustGet(s, database.Primary)
	return event.Deps{
		DB:          src.Root,
		DbType:      src.Dialect,
		TxExecutor:  plugin.MustGet(s, database.Tx),
		IDGenerator: plugin.MustGet(s, ids.Primary),
		AppName:     plugin.MustGet(s, base.App).Name(),
	}
}

func PublisherDefinition() plugin.Definition {
	return plugin.Configured(PublisherName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.PublisherEnabled {
			return plugin.Disabled(SectionKey + ".publisher_enabled=false")
		}
		return plugin.Value(events.Publisher, persistence(), func(_ context.Context, s plugin.Scope) (events.Sender, error) {
			return event.NewOutboxPublisher(dependencies(s), c.ToConfig())
		}, nil)
	}).ActivatedBy(SectionKey + ".publisher_enabled")
}

func ReceiverDefinition() plugin.Definition {
	return plugin.Configured(ReceiverName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.ReceiverEnabled {
			return plugin.Disabled(SectionKey + ".receiver_enabled=false")
		}
		needs := append(persistence(), cache.Locks.Port(), cache.Service.Port())
		return plugin.Value(events.Receiver, needs, func(_ context.Context, s plugin.Scope) (wire.Receiver, error) {
			deps := dependencies(s)
			deps.DistLockFactory = plugin.MustGet(s, cache.Locks)
			deps.Redis = plugin.MustGet(s, cache.Service)
			return event.NewInboxReceiver(deps, c.ToConfig())
		}, nil)
	}).ActivatedBy(SectionKey + ".receiver_enabled")
}

func SchedulerDefinition() plugin.Definition {
	return plugin.Configured(SchedulerName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.OutboxDispatchEnabled && !c.InboxSchedulerEnabled {
			return plugin.Disabled("event scheduler disabled")
		}
		cfg := c.schedulerConfig()
		spec := plugin.Spec{
			Entry:    plugin.Worker,
			Enabled:  true,
			Requires: append(persistence(), cache.Locks.Port()),
			New:      func() plugin.Unit { return &unit{cfg: cfg} },
		}
		if cfg.OutboxEnabled || cfg.InboxReplay == event.ReplayRequired {
			spec.Requires = append(spec.Requires, events.Confirmed.Port())
		} else if cfg.InboxReplay != event.ReplayOff {
			spec.Optional = []plugin.Port{events.Confirmed.Port()}
			if !cfg.InboxCleanupEnabled {
				spec.RunIfAvailable = []plugin.Port{events.Confirmed.Port(), events.Transport.Port()}
				spec.Reason = "inbox_replay=auto without transport or cleanup"
			}
			spec.Constraints = []plugin.Constraint{{IfPresent: events.Transport.Port(), Require: events.Confirmed.Port()}}
		}
		return spec
	}).ActivatedBy(SectionKey+".outbox_dispatch_enabled", SectionKey+".inbox_scheduler_enabled")
}

type unit struct {
	cfg       event.Config
	scheduler *event.Scheduler
}

func (u *unit) Init(_ context.Context, s plugin.Scope) error {
	deps := dependencies(s)
	deps.DistLockFactory = plugin.MustGet(s, cache.Locks)
	if u.cfg.OutboxEnabled || u.cfg.InboxReplay == event.ReplayRequired {
		deps.Transport = plugin.MustGet(s, events.Confirmed)
	} else if u.cfg.InboxReplay != event.ReplayOff {
		pub, _, err := plugin.Find(s, events.Confirmed)
		if err != nil {
			return err
		}
		deps.Transport = pub
	}
	scheduler, err := event.NewScheduler(deps, u.cfg)
	u.scheduler = scheduler
	return err
}

func (u *unit) Start(_ context.Context, g plugin.Tasks) error {
	return u.scheduler.Prepare(g.Active(), roundrobin.Managed(g))
}
func (u *unit) Drain(ctx context.Context) error { return u.scheduler.Drain(ctx) }
func (u *unit) Close(context.Context) error {
	if u.scheduler == nil {
		return nil
	}
	return u.scheduler.Close()
}
