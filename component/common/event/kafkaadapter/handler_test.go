package kafkaadapter

import (
	"context"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/event/wire"
	"github.com/hwwadmin/yomi-boot/component/common/kafka"
)

type receiverFunc func(context.Context, wire.Delivery, wire.Handler) wire.Outcome

func (f receiverFunc) Receive(ctx context.Context, msg wire.Delivery, h wire.Handler) wire.Outcome {
	return f(ctx, msg, h)
}

func TestWrapPreservesDeliveryAndCommitDecision(t *testing.T) {
	msg := kafka.Message{Topic: "orders", Partition: 3, Offset: 1 << 40, Value: []byte("body")}
	for _, tc := range []struct {
		name    string
		outcome wire.Outcome
		want    kafka.ConsumeResult
	}{
		{"persisted", wire.Ack, kafka.ConsumeOK},
		{"invalid", wire.Drop, kafka.ConsumeDrop},
		{"retry", wire.Retry, kafka.ConsumeRetryManaged},
		{"unknown", wire.Outcome(99), kafka.ConsumeRetryManaged},
		{"panic", wire.Retry, kafka.ConsumeRetryManaged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recv := receiverFunc(func(ctx context.Context, d wire.Delivery, h wire.Handler) wire.Outcome {
				if ctx != t.Context() || d.Topic != msg.Topic || d.Position != "kafka:3:1099511627776" || string(d.Value) != "body" || h == nil {
					t.Fatal(d)
				}
				if tc.name == "panic" {
					panic("receiver failed")
				}
				return tc.outcome
			})
			handle := Wrap(recv, func(context.Context, wire.Event) error { return nil })
			if got := handle(t.Context(), msg); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
