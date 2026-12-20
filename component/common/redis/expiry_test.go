package redis

import (
	"context"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/redis/redistest"
)

func TestRedisExpiryMilliseconds(t *testing.T) {
	c, done := redistest.NewClient(t)
	defer done()
	r := NewRedisHelper(c)
	ctx := context.Background()
	if e := r.OpsHash4Set(ctx, "h", map[string]any{"a": "b"}, 500*time.Microsecond); e != nil {
		t.Fatal(e)
	}
	d, e := c.PTTL(ctx, "h").Result()
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("hash requested TTL 500us, PTTL=%d (-1 means persistent)", int64(d))
	if d == -1 {
		t.Error("positive ttl became persistent")
	}
	if e := r.OpsStr4SetNoTTL(ctx, "k", "v"); e != nil {
		t.Fatal(e)
	}
	if ok, e := r.OpsKey4Expire(ctx, "k", 1500*time.Millisecond); e != nil || !ok {
		t.Fatal(e)
	}
	d, e = c.PTTL(ctx, "k").Result()
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("expire requested 1500ms, actual PTTL %v", d)
	if d <= time.Second || d > 1500*time.Millisecond {
		t.Error("lost sub-second part")
	}
}
