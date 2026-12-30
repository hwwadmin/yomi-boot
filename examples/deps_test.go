package examples_test

import (
	"os/exec"
	"strings"
	"testing"
)

// 检验入口的实际传递依赖。精简应用不能通过日志、链路追踪或聚合包隐式引入 Web 栈。
func TestMinimalDependencies(t *testing.T) {
	web := []string{"github.com/gin-gonic/gin", "github.com/hwwadmin/yomi-boot/boot/server", "github.com/hwwadmin/yomi-boot/component/core/response"}
	worker := []string{"gorm.io/", "github.com/segmentio/kafka-go", "github.com/hwwadmin/yomi-boot/component/common/oss"}
	minimal := []string{"github.com/redis/go-redis/", "github.com/hwwadmin/yomi-boot/plugin/builtin"}
	for _, tc := range []struct {
		name               string
		targets, forbidden []string
	}{
		{"all-packages", []string{"-test", "../..."}, []string{"github.com/gin-gonic/gin", "gorm.io/", "go.uber.org/zap"}},
		{"event-runtime", []string{"../plugin/builtin/event", "../component/common/event"}, append(web, "github.com/segmentio/kafka-go", "github.com/hwwadmin/yomi-boot/component/common/kafka")},
		{"events", []string{"../plugin/contract/events"}, append(append(web, worker...), minimal...)},
		{"record-runtime", []string{"../plugin/builtin/httprecord", "../component/common/httprecord"}, append(append(web, worker...), "github.com/redis/go-redis/")},
		{"record-kafka", []string{"../plugin/builtin/httprecord/kafkarecord"}, append(web, "github.com/redis/go-redis/")},
		{"record-stream", []string{"../plugin/builtin/httprecord/streamrecord"}, append(web, worker...)},
		{"record-http", []string{"../component/common/httprecord/recordhttp"}, append(worker, "github.com/redis/go-redis/", "github.com/hwwadmin/yomi-boot/component/common/token")},
		{"records", []string{"../plugin/contract/records"}, append(append(web, worker...), minimal...)},
		{"ratelimit", []string{"../plugin/builtin/redisratelimit", "../plugin/contract/ratelimit"}, append(web, worker...)},
		{"worker", []string{"./worker"}, append(append(web, worker...), minimal...)},
		{"minimal-http", []string{"./minimal-http"}, append(append(web, worker...), minimal...)},
		{"stream-worker", []string{"./stream-worker"}, append(web, worker...)},
		{"infrastructure", []string{"../plugin/builtin/db", "../plugin/builtin/kafka", "../plugin/builtin/redisstream", "../plugin/builtin/idempotency", "../plugin/builtin/logger"}, web},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"list", "-deps"}, tc.targets...)
			out, err := exec.CommandContext(t.Context(), "go", args...).CombinedOutput()
			if err != nil {
				t.Fatalf("go list: %v\n%s", err, out)
			}
			for dep := range strings.Lines(string(out)) {
				dep = strings.TrimSpace(dep)
				for _, prefix := range tc.forbidden {
					if strings.HasPrefix(dep, prefix) {
						t.Errorf("%s includes %s", tc.name, dep)
					}
				}
			}
		})
	}
}
