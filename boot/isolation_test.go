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

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/boot/base"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/logger"
	"github.com/hwwadmin/yomi-boot/masking"
	"github.com/hwwadmin/yomi-boot/web"
	"github.com/hwwadmin/yomi-boot/web/response"
	"github.com/hwwadmin/yomi-boot/web/router"
)

type instanceAPI struct {
	response.DefaultEncoder
	name string
}

func (api instanceAPI) EncodeSuccess(w http.ResponseWriter, req *http.Request, _ any) {
	_, _ = io.WriteString(w, api.name)
}

func (api instanceAPI) Routes(register func(string, http.HandlerFunc)) {
	register("GET /probe", func(w http.ResponseWriter, req *http.Request) {
		logger.Info(req.Context(), "probe."+api.name, "phone", "unmasked-value")
		response.For(req).EncodeSuccess(w, req, nil)
	})
}

type runningInstance struct {
	r              *app.Runtime
	url, dir, name string
}

func startInstance(t *testing.T, ctx context.Context, name, zone string) runningInstance {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	yaml := fmt.Sprintf(`app: {name: %s, env: test, timezone: %s}
log:
  dir: %s
  console_enabled: false
  mask_sensitive: true
  rotation: {max_size_mb: 1, retention_days: 1, max_backups: 1, max_total_mb: 1}
http: {port: 8080}
masking:
  placeholder: masked-%s
  rules:
    - keys: [phone]
      strategy: redact
`, name, zone, filepath.ToSlash(dir), name)
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := config.Load(path, cfg.Sections()...); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	r := app.New(app.Options{}, func(ctx context.Context, r *app.Runtime) error {
		services, err := base.Open(ctx, r, cfg.Config)
		if err != nil {
			return err
		}
		api := instanceAPI{name: name}
		routes := web.Routing{Encoder: api, Registrars: []router.Registrar{api}}
		listener, err := web.NewListener(cfg.HTTP.ToConfig(), routes, cfg.Middleware()...)
		if err != nil {
			return err
		}
		listener.Listen = func(context.Context, string, string) (net.Listener, error) { return ln, nil }
		web.Serve(r, listener, services.Log.BindContext)
		return nil
	})
	go func() { _ = r.Run(ctx) }()
	t.Cleanup(func() {
		r.RequestStop(nil)
		wait, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.Wait(wait); err != nil {
			t.Error(err)
		}
	})
	for {
		s := r.Snapshot()
		if s.State == app.Running {
			break
		}
		if s.State == app.Stopped || ctx.Err() != nil {
			t.Fatalf("startup: %+v", s)
		}
		time.Sleep(time.Millisecond)
	}
	return runningInstance{r: r, url: "http://" + ln.Addr().String() + "/probe", dir: dir, name: name}
}

// 两个应用分别输出响应和脱敏日志，停止其中一个不能影响另一个。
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
