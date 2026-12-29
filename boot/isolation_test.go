package boot

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/boot/transport/httpserver"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/masking"
	"github.com/hwwadmin/yomi-boot/component/core/response"
	"github.com/hwwadmin/yomi-boot/component/core/router"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// 两个引擎同时处理相同请求。每次写出各自的响应和脱敏日志，停止其中一个不能影响另一个。
type instanceAPI struct {
	response.DefaultEncoder
	name string
}

func (api instanceAPI) EncodeSuccess(c *gin.Context, _ any) { c.String(http.StatusOK, api.name) }
func (api instanceAPI) Routes(group *gin.RouterGroup) {
	group.GET("/probe", func(c *gin.Context) {
		logger.Info(c.Request.Context(), "probe."+api.name, "phone", "unmasked-value")
		response.For(c).EncodeSuccess(c, nil)
	})
}

type runningInstance struct {
	r              *app.Runtime
	url, dir, name string
}

func startInstance(t *testing.T, ctx context.Context, name, zone string, customize ...func(*app.Builder)) runningInstance {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	cfg := fmt.Sprintf(`app: {name: %s, env: test, timezone: %s}
log:
  dir: %s
  console_enabled: false
  mask_sensitive: true
  rotation: {max_size_mb: 1, retention_days: 1, max_backups: 1, max_total_mb: 1}
http: {port: 8080}
snowflake: {worker_id: 1}
masking:
  placeholder: masked-%s
  rules:
    - keys: [phone]
      strategy: redact
`, name, zone, filepath.ToSlash(dir), name)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := New(app.Options{ConfigPath: path})
	if err != nil {
		t.Fatal(err)
	}
	for _, apply := range customize {
		apply(b)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	spec := httpserver.Spec(func() *http.Server { return &http.Server{} })
	spec.New = func() plugin.Unit {
		return &httpserver.Listener{Server: &http.Server{}, Listen: func(context.Context, string, string) (net.Listener, error) { return ln, nil }}
	}
	if err = b.Replace("http.listen", plugin.Fixed("http.listen", spec)); err != nil {
		t.Fatal(err)
	}
	api := instanceAPI{name: name}
	if err = b.Use(server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) {
		return server.Routing{Encoder: api, Registrars: []router.Registrar{api}}, nil
	})); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = r.Run(ctx) }()
	t.Cleanup(func() {
		r.RequestStop(nil)
		wait, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.Wait(wait); err != nil {
			t.Error(err)
		}
	})
	for !r.Snapshot().Ready {
		if s := r.Snapshot(); s.State == app.Failed || s.State == app.Stopped || ctx.Err() != nil {
			t.Fatalf("startup: %+v", s)
		}
		time.Sleep(time.Millisecond)
	}
	return runningInstance{r: r, url: "http://" + ln.Addr().String() + "/probe", dir: dir, name: name}
}

func TestConcurrentStandardInstances(t *testing.T) {
	oldZone, oldMask := time.Local, masking.Current()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a := startInstance(t, ctx, "alpha", "UTC")
	b := startInstance(t, ctx, "beta", "Asia/Shanghai")
	request := func(instance runningInstance) {
		t.Helper()
		client := http.Client{Timeout: 2 * time.Second}
		res, err := client.Get(instance.url)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || string(body) != instance.name {
			t.Fatalf("%s: %d %q %v", instance.name, res.StatusCode, body, err)
		}
	}
	stop := func(instance runningInstance, other string) {
		t.Helper()
		instance.r.RequestStop(nil)
		if err := instance.r.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(instance.dir, "info", "info.log"))
		if err != nil {
			t.Fatal(err)
		}
		log := string(data)
		if !strings.Contains(log, "probe."+instance.name) || !strings.Contains(log, "masked-"+instance.name) || strings.Contains(log, "unmasked-value") || strings.Contains(log, "probe."+other) {
			t.Errorf("log isolation: %s", log)
		}
	}
	request(a)
	request(b)
	stop(a, b.name)
	request(b)
	stop(b, a.name)
	if oldZone != time.Local || oldMask != masking.Current() {
		t.Fatal("process defaults changed")
	}
}
