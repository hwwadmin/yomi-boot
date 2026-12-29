package kafka

import (
	"context"
	"errors"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/core/task"
	kafkago "github.com/segmentio/kafka-go"
)

func TestManagedStopDuringHandler(t *testing.T) {
	for _, tc := range []struct {
		outcome ConsumeResult
		commit  bool
	}{
		{ConsumeOK, true}, {ConsumeDrop, true}, {ConsumeRetry, false}, {ConsumeRetryManaged, false},
	} {
		t.Run(tc.outcome.String(), func(t *testing.T) {
			intake, stop := context.WithCancel(t.Context())
			defer stop()
			var admitted, committed bool
			reader := &scriptedReader{onCommit: func() {
				if !admitted {
					t.Error("released admission before commit")
				}
				committed = true
			}}
			c := consumer{reader: reader, work: &task.Work{Intake: intake, Active: t.Context(), Admit: func() (func(), bool) {
				admitted = true
				return func() { admitted = false }, true
			}}}
			calls := 0
			err := c.processFetched(intake, func(ctx context.Context, _ Message) ConsumeResult {
				calls++
				stop()
				if ctx.Err() != nil || !admitted {
					t.Error("in-flight handler interrupted")
				}
				return tc.outcome
			}, kafkago.Message{Offset: 1})
			if calls != 1 || admitted || committed != tc.commit || (tc.commit && err != nil) || (!tc.commit && !errors.Is(err, context.Canceled)) {
				t.Fatalf("calls=%d committed=%v admitted=%v err=%v", calls, committed, admitted, err)
			}
		})
	}
}
