package examples_test

import (
	"os/exec"
	"strings"
	"testing"
)

// 检验可执行入口的实际传递依赖，防止新增基础包间接把标准预设带回精简应用。
func TestMinimalDependencies(t *testing.T) {
	for _, target := range []string{"./worker", "./minimal-http"} {
		t.Run(target, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", target)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("go list: %v\n%s", err, out)
			}
			for dep := range strings.Lines(string(out)) {
				dep = strings.TrimSpace(dep)
				for _, forbidden := range []string{"github.com/gin-gonic/gin", "gorm.io/", "github.com/segmentio/kafka-go", "github.com/redis/go-redis/", "github.com/hwwadmin/yomi-boot/plugin/builtin", "github.com/hwwadmin/yomi-boot/component/common/oss"} {
					if strings.HasPrefix(dep, forbidden) {
						t.Errorf("%s includes %s", target, dep)
					}
				}
			}
		})
	}
}
