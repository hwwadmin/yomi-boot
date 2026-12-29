package boot

import (
	"context"
	"errors"
	"testing"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func TestReplayPolicyAtBuild(t *testing.T) {
	const resources = `snowflake: {worker_id: 1}
db: {enabled: true, type: mysql, host: localhost, port: 3306, user: demo, database: demo, max_open_conns: 5, max_idle_conns: 2, conn_max_lifetime_minutes: 10, conn_max_idle_time_minutes: 5}
redis: {enabled: true, addr: "127.0.0.1:6379"}
`
	const noAck = `kafka: {publisher_enabled: true, brokers: ["127.0.0.1:9092"], required_acks: 0, dial_timeout_seconds: 3}
`
	const confirmed = `kafka: {publisher_enabled: true, brokers: ["127.0.0.1:9092"], required_acks: 1, dial_timeout_seconds: 3}
`
	for _, tc := range []struct {
		name, broker, flags string
		want                error
	}{
		{"auto absent", "", "inbox_enabled: true", nil},
		{"auto unconfirmed", noAck, "inbox_enabled: true", app.ErrConflict},
		{"auto confirmed", confirmed, "inbox_enabled: true", nil},
		{"off", noAck, "inbox_enabled: true, inbox_replay: off", nil},
		{"required absent", "", "inbox_enabled: true, inbox_replay: required", app.ErrMissing},
		{"required confirmed", confirmed, "inbox_enabled: true, inbox_replay: required", nil},
		{"outbox unconfirmed", noAck, "outbox_enabled: true, inbox_replay: off", app.ErrMissing},
		{"invalid", "", "inbox_enabled: true, inbox_replay: unknown", app.ErrConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := standard(t, 8082, resources+tc.broker+"event: {"+tc.flags+"}\n")
			if err := b.Use(server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) { return server.Routing{}, nil })); err != nil {
				t.Fatal(err)
			}
			_, err := b.Build(t.Context())
			if !errors.Is(err, tc.want) {
				t.Fatalf("Build error = %v, want %v", err, tc.want)
			}
		})
	}
}
