package boot

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hwwadmin/yomi-boot/boot/base"
	"github.com/hwwadmin/yomi-boot/config"
)

func TestAccessMiddlewareFollowsConfig(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "log.yml")
		yaml := fmt.Sprintf(`log:
  dir: logs
  rotation: {max_size_mb: 1, retention_days: 1, max_backups: 1, max_total_mb: 1}
  access: {enabled: %t}
`, enabled)
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		var c Config
		if err := config.Load(path, config.Bind(base.LogSectionKey, &c.Log)); err != nil {
			t.Fatal(err)
		}
		want := 4
		if enabled {
			want++
		}
		if got := len(c.Middleware()); got != want {
			t.Fatalf("enabled=%t got %d layers, want %d", enabled, got, want)
		}
	}
}
