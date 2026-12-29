package wire

import (
	"context"
	"errors"
)

// Transport 同步投递事件。支持确认的实现仅在目标代理确认接收后返回成功。
type Transport interface {
	Send(context.Context, Event) error
	WaitsForAck() bool
}

var ErrAckRequired = errors.New("event: 可靠投递需要支持同步确认的传输实现")

func RequireAck(t Transport) error {
	if t == nil || !t.WaitsForAck() {
		return ErrAckRequired
	}
	return nil
}
