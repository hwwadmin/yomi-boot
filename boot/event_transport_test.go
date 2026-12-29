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

func TestKafkaAdapterDemandAndAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name, acks string
		port       plugin.Port
		want       error
	}{
		{"ordinary", "", broker.Publish.Port(), nil},
		{"unconfirmed", ", required_acks: 0", events.Transport.Port(), nil},
		{"confirmed unavailable", ", required_acks: 0", events.Confirmed.Port(), app.ErrMissing},
		{"confirmed invalid sender", "", events.Confirmed.Port(), wire.ErrAckRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := standard(t, 8082, "snowflake: {worker_id: 1}\nkafka: {publisher_enabled: true, dial_timeout_seconds: 3, brokers: [\"localhost:9092\"]"+tc.acks+"}\n")
			if err := b.Remove("http.listen"); err != nil {
				t.Fatal(err)
			}
			sender := &plainSender{}
			publisher := plugin.Value(broker.Publish, nil, func(context.Context, plugin.Scope) (kafka.Sender, error) { return sender, nil }, nil)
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
				case events.Transport.Port():
					tr := plugin.MustGet(s, events.Transport)
					send = func(ctx context.Context) error {
						e := wire.Event{Topic: "orders", EventID: "id"}
						if !errors.Is(wire.SendConfirmed(ctx, tr, e), wire.ErrAckRequired) {
							return errors.New("unconfirmed transport accepted")
						}
						return tr.Send(ctx, e)
					}
				default:
					panic("invalid confirmed sender should fail before Init")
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
			if tc.want == nil && (sender.calls != 1 || sender.key != "id") {
				t.Fatal(sender.calls, sender.key)
			}
			if tc.want != nil && sender.calls != 0 {
				t.Fatal(sender.calls)
			}
		})
	}
}
