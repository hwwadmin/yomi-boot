package streamrecord

import (
	"strings"
	"testing"
)

func TestRedisConsumerName(t *testing.T) {
	name := redisConsumerName("")
	if !strings.HasPrefix(name, "httprecord-") {
		t.Fatalf("消费者名 = %q，期望以 httprecord- 开头", name)
	}
}
