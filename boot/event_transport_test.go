package boot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/plugin"
	kafkaplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/kafka"
	"github.com/hwwadmin/yomi-boot/plugin/contract/broker"
	"github.com/hwwadmin/yomi-boot/plugin/contract/events"
)

// 仅实现普通 Kafka 发送接口，不能声称已经收到 broker 确认。
type plainSender struct {
	kafka.Sender
	calls int
	key   string
}

func (p *plainSender) PublishJSON(_ context.Context, _, key string, _ any) error {
	p.calls++
	p.key = key
	return nil
}

type confirmingSender struct{ *plainSender }

func (confirmingSender) WaitsForAck() bool { return true }

func TestKafkaAdapterDemandAndAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name, acks string
		port       plugin.Port
		confirmed  bool
		remove     bool
		want       error
	}{
		{name: "ordinary", port: broker.Publish.Port()},
		{name: "ordinary without adapter", port: broker.Publish.Port(), remove: true},
		{name: "unconfirmed", acks: ", required_acks: 0", port: events.Transport.Port()},
		{name: "confirmed unavailable", acks: ", required_acks: 0", port: events.Confirmed.Port(), want: app.ErrMissing},
		{name: "confirmed invalid sender", port: events.Confirmed.Port(), want: wire.ErrAckRequired},
		{name: "default checks all declared outputs", port: events.Transport.Port(), want: wire.ErrAckRequired},
		{name: "acks one checks all declared outputs", acks: ", required_acks: 1", port: events.Transport.Port(), want: wire.ErrAckRequired},
		{name: "default confirmed", port: events.Confirmed.Port(), confirmed: true},
		{name: "acks all", acks: ", required_acks: -1", port: events.Transport.Port(), confirmed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := standard(t, 8082, "snowflake: {worker_id: 1}\nkafka: {publisher_enabled: true, dial_timeout_seconds: 3, brokers: [\"localhost:9092\"]"+tc.acks+"}\n")
			if err := b.Remove("http.listen"); err != nil {
				t.Fatal(err)
			}
			if tc.remove {
				if err := b.Remove(kafkaplugin.EventTransportName); err != nil {
					t.Fatal(err)
				}
			}
			sender := &plainSender{}
			publisher := plugin.Value(broker.Publish, nil, func(context.Context, plugin.Scope) (kafka.Sender, error) {
				if tc.confirmed {
					return confirmingSender{sender}, nil
				}
				return sender, nil
			}, nil)
			if err := b.Replace(kafkaplugin.PublisherName, plugin.Fixed(kafkaplugin.PublisherName, publisher)); err != nil {
				t.Fatal(err)
			}
			var r *app.Runtime
			job := plugin.Job("orders", []plugin.Port{tc.port}, func(s plugin.Scope) plugin.StartFunc {
				var send func(context.Context) error
				switch tc.port {
				case broker.Publish.Port():
					p := plugin.MustGet(s, broker.Publish)
					send = func(ctx context.Context) error { return p.PublishJSON(ctx, "orders", "id", nil) }
				case events.Transport.Port(), events.Confirmed.Port():
					key := events.Transport
					if tc.port == events.Confirmed.Port() {
						key = events.Confirmed
					}
					tr := plugin.MustGet(s, key)
					send = func(ctx context.Context) error {
						e := wire.Event{Topic: "orders", EventID: "id"}
						if tc.confirmed {
							return wire.SendConfirmed(ctx, tr, e)
						}
						if !errors.Is(wire.SendConfirmed(ctx, tr, e), wire.ErrAckRequired) {
							return errors.New("unconfirmed transport accepted")
						}
						return tr.Send(ctx, e)
					}
				}
				return func(_ context.Context, g plugin.Tasks) error {
					return g.Loop("send", func(w plugin.Work) error { err := send(w.Active); r.RequestStop(nil); return err })
				}
			})
			if err := b.Use(server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) { return server.Routing{}, nil }), job); err != nil {
				t.Fatal(err)
			}
			var err error
			r, err = b.Build(t.Context())
			if tc.want == app.ErrMissing {
				if !errors.Is(err, app.ErrMissing) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.port == broker.Publish.Port() {
				for _, step := range r.Plan().Steps {
					if step.ID == kafkaplugin.EventTransportName {
						t.Fatal("unused event adapter")
					}
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err = r.Run(ctx); !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
			if tc.want == wire.ErrAckRequired {
				phase, ok := errors.AsType[*app.LifecycleError](err)
				if !ok || phase.PluginID != kafkaplugin.EventTransportName || phase.Phase != "init" {
					t.Fatalf("expected adapter Init to reject the sender, got %v", err)
				}
			}
			if tc.want == nil && (sender.calls != 1 || sender.key != "id") {
				t.Fatal(sender.calls, sender.key)
			}
			if tc.want != nil && sender.calls != 0 {
				t.Fatal(sender.calls)
			}
		})
	}
}
