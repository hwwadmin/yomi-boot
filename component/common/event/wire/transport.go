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

// SendConfirmed 在可靠投递边界再次核对确认能力，普通发送无需此约束。
func SendConfirmed(ctx context.Context, t Transport, evt Event) error {
	if err := RequireAck(t); err != nil {
		return err
	}
	return t.Send(ctx, evt)
}
