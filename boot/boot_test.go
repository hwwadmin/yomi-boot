package boot

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ids"
)

func standard(t *testing.T, port int, extra string) *app.Builder {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "app.yml")
	body := fmt.Sprintf(`app:
  name: boot-test
  env: test
  timezone: UTC
log:
  dir: %s
  rotation:
    max_size_mb: 1
    retention_days: 1
    max_backups: 1
    max_total_mb: 1
http:
  port: %d
%s`, filepath.ToSlash(filepath.Join(dir, "logs")), port, extra)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := New(app.Options{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type constantID struct{}

func (constantID) NextID() (int64, error) { return 42, nil }

func TestServeGinMode(t *testing.T) {
	original := gin.Mode()
	t.Cleanup(func() { gin.SetMode(original) })
	for _, tc := range []struct{ name, env, initial, want string }{
		{"default", "", gin.DebugMode, gin.ReleaseMode},
		{"explicit debug", gin.DebugMode, gin.DebugMode, gin.DebugMode},
		{"test mode", "", gin.TestMode, gin.TestMode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(gin.EnvGinMode, tc.env)
			gin.SetMode(tc.initial)
			b := standard(t, 8080, "snowflake:\n  worker_id: 1\n")
			// 在创建引擎之前检查模式，随后终止装配，避免实际监听端口。
			stop := errors.New("stop after checking Gin mode")
			var got string
			if err := b.Use(server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) {
				got = gin.Mode()
				return server.Routing{}, stop
			})); err != nil {
				t.Fatal(err)
			}
			if err := Serve(b); !errors.Is(err, stop) || got != tc.want {
				t.Fatalf("mode=%q, want %q, err=%v", got, tc.want, err)
			}
		})
	}
}

func TestStandardReplacementAndBindFailure(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	b := standard(t, ln.Addr().(*net.TCPAddr).Port, "")
	fake := plugin.Fixed("snowflake", plugin.Value(ids.Primary, nil, func(context.Context, plugin.Scope) (snowflake.Generator, error) { return constantID{}, nil }, nil))
	if err := b.Replace("snowflake", fake); err != nil {
		t.Fatal(err)
	}
	if err := b.RemoveSection("snowflake"); err != nil {
		t.Fatal(err)
	}
	var result int64
	if err := b.Use(server.Wire([]plugin.Port{ids.Primary.Port()}, func(_ context.Context, s plugin.Scope) (server.Routing, error) {
		id, err := plugin.MustGet(s, ids.Primary).NextID()
		result = id
		return server.Routing{}, err
	})); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	plan := r.Plan()
	for _, id := range []string{"db", "token", "httprecord", "http.record", "http.token"} {
		if !slices.ContainsFunc(plan.Skipped, func(s app.Skip) bool { return s.ID == id }) {
			t.Fatalf("missing disabled plugin %s: %+v", id, plan)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err = r.Run(ctx)
	if err == nil || result != 42 || !strings.Contains(err.Error(), "http.listen") {
		t.Fatalf("id=%d err=%v", result, err)
	}
}

func TestStandardRequiresDependenciesBeforeConnecting(t *testing.T) {
	for _, tc := range []struct{ extra, missing string }{
		{"token:\n  enabled: true\n  token_ttl_minutes: 10\n  store_prefix: boot\n", "redis.service"},
		{"http_record:\n  enabled: true\n  provider: memory\n", "record.handler"},
		{"event:\n  publisher_enabled: true\n", "db.primary"},
	} {
		b := standard(t, 8080, "snowflake:\n  worker_id: 1\n"+tc.extra)
		_, err := b.Build(t.Context())
		if !errors.Is(err, app.ErrMissing) || !strings.Contains(err.Error(), tc.missing) {
			t.Errorf("%s: %v", tc.missing, err)
		}
	}
}
