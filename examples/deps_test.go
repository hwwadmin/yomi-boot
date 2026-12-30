package examples_test

import (
	"os/exec"
	"strings"
	"testing"
)

// 检验入口的实际传递依赖。精简应用不能通过日志、链路追踪或聚合包隐式引入 Web 栈。
func TestMinimalDependencies(t *testing.T) {
	const root = "github.com/hwwadmin/yomi-boot"
	heavy := []string{"github.com/spf13/viper", root + "-infra", "github.com/gin-gonic/gin", "gorm.io/", "go.uber.org/zap", "github.com/aws/", "github.com/aliyun/", "github.com/go-sql-driver/", "github.com/jackc/", "github.com/redis/", "github.com/segmentio/kafka-go", "github.com/testcontainers/"}
	for _, tc := range []struct {
		name               string
		targets, forbidden []string
	}{
		{"lifecycle", []string{"../app", "../task"}, []string{root + "/config", root + "/plugin", root + "/capability", "github.com/go-viper/", "gopkg.in/yaml"}},
		{"framework", []string{"-test", "../..."}, heavy},
		{"worker", []string{"./worker", "../boot/base"}, []string{root + "/web"}},
		{"minimal-http", []string{"./minimal-http"}, []string{root + "/web/router", root + "/web/middleware", root + "/web/response", root + "/boot"}},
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
