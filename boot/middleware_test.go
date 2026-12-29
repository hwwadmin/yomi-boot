package boot

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/base"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ids"
)

type (
	logKey  struct{}
	testLog struct{}
)

func (testLog) BindContext(ctx context.Context) context.Context {
	count, _ := ctx.Value(logKey{}).(int)
	return context.WithValue(ctx, logKey{}, count+1)
}

func TestStandardPruningAndOrderedMiddleware(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	instance := startInstance(t, ctx, "lite", "UTC", func(b *app.Builder) {
		for _, id := range []string{"token", "httprecord"} {
			if err := b.Remove(id); err != nil {
				t.Fatal(err)
			}
		}
		for _, section := range []string{"token", "http_record", "cors"} {
			if err := b.RemoveSection(section); err != nil {
				t.Fatal(err)
			}
		}
		logger := plugin.Fixed("logger", plugin.Value(base.Log, nil, func(context.Context, plugin.Scope) (plugin.ContextBinder, error) { return testLog{}, nil }, nil))
		if err := b.Replace("logger", logger); err != nil {
			t.Fatal(err)
		}
		generator := plugin.Fixed("snowflake", plugin.Value(ids.Primary, nil, func(ctx context.Context, _ plugin.Scope) (snowflake.Generator, error) {
			if ctx.Value(logKey{}) != 1 {
				t.Error("lost preset context on replacement")
			}
			return constantID{}, nil
		}, nil))
		if err := b.Replace("snowflake", generator); err != nil {
			t.Fatal(err)
		}
		for _, item := range []struct {
			id    string
			order int
		}{{"third", 650}, {"first", 150}, {"second", 150}} {
			spec := server.Middleware(item.order, nil, func(plugin.Scope) gin.HandlerFunc {
				return func(c *gin.Context) {
					if c.Request.Context().Value(logKey{}) != 1 {
						t.Error("missing or repeated context binding")
					}
					c.Writer.Header().Add("X-Layer", item.id)
					c.Next()
				}
			})
			if err := b.Use(plugin.Fixed(item.id, spec)); err != nil {
				t.Fatal(err)
			}
		}
	})
	plan := instance.r.Plan()
	layers := plan.Contributors[server.Layers.Port().Name()]
	for _, id := range []string{"http.cors", "http.token", "http.record"} {
		if slices.Contains(layers, id) {
			t.Fatalf("pruned layer still present %v", layers)
		}
	}
	client := http.Client{Timeout: 2 * time.Second}
	res, err := client.Get(instance.url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK || !slices.Equal(res.Header.Values("X-Layer"), []string{"first", "second", "third"}) {
		t.Fatal(res.StatusCode, res.Header)
	}
}
