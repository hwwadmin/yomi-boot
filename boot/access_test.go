package boot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/boot/base"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/web"
)

func TestAccessRemovalUsesNestedActivationKey(t *testing.T) {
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
		for _, section := range []func() config.Section{
			base.LogSection,
			base.HTTPLogSection(web.Layers),
		} {
			b := app.New(app.Options{ConfigPath: path})
			if err := b.Section(section); err != nil {
				t.Fatal(err)
			}
			for _, d := range standardMiddleware() {
				if d.ID != "http.access" {
					continue
				}
				if err := b.Use(d); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.Remove("http.access"); err != nil {
				t.Fatal(err)
			}
			_, err := b.Build(t.Context())
			if enabled && (!errors.Is(err, app.ErrConfig) || !strings.Contains(err.Error(), "log.access.enabled")) || !enabled && err != nil {
				t.Fatal(enabled, err)
			}
		}
	}
}
