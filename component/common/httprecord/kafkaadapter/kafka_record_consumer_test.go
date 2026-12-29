package kafkaadapter

import (
	"testing"

	yomikafka "github.com/hwwadmin/yomi-boot/component/common/kafka"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
)

// TestMapRecordHandlerResultToKafka 验证 accesslog.Result 到 Kafka ConsumeResult 的映射
func TestMapRecordHandlerResultToKafka(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   accesslog.Result
		want yomikafka.ConsumeResult
	}{
		{name: "ok", in: accesslog.HandleOK(), want: yomikafka.AckOK()},
		{name: "retry", in: accesslog.HandleRetry(), want: yomikafka.Retry()},
		{name: "drop", in: accesslog.HandleDrop(), want: yomikafka.AckDrop()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := mapRecordHandlerResultToKafka(tc.in)
			if got != tc.want {
				t.Fatalf("mapRecordHandlerResultToKafka() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestMapRecordHandlerResultToKafka_UnknownStatus(t *testing.T) {
	unknown := accesslog.Result{Status: accesslog.Status(99)}
	if got := mapRecordHandlerResultToKafka(unknown); got != yomikafka.AckDrop() {
		t.Fatalf("未知状态应丢弃 Kafka 消息: %v", got)
	}
}
