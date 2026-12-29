package wire

import "context"

// Delivery 保留实际来源和稳定的投递位点。同一消息重试时 Position 不变，重新投递时使用新位点。
type Delivery struct {
	Topic    string
	Position string
	Value    []byte
}

type Handler func(context.Context, Event) error

// Outcome 零值要求保留消息。只有完成持久化或明确丢弃才可向传输层确认。
type Outcome uint8

const (
	Retry Outcome = iota
	Ack
	Drop
)

type Receiver interface {
	Receive(context.Context, Delivery, Handler) Outcome
}
