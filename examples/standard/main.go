// 从仓库根目录运行 go run ./examples/standard，访问 http://127.0.0.1:8081/hello。
package main

import (
	"context"
	"log"
	"net/http"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/boot"
	"github.com/hwwadmin/yomi-boot/boot/base"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/web"
	"github.com/hwwadmin/yomi-boot/web/handler"
	"github.com/hwwadmin/yomi-boot/web/router"
)

type api struct{}

func (api) Routes(register func(string, http.HandlerFunc)) {
	register("GET /hello", func(w http.ResponseWriter, r *http.Request) { handler.WriteSuccess(w, r, "hello") })
}

func run() error {
	var cfg boot.Config
	if err := config.Load("examples/standard/config.yml", cfg.Sections()...); err != nil {
		return err
	}
	return boot.Serve(app.New(app.Options{}, func(ctx context.Context, r *app.Runtime) error {
		services, err := base.Open(ctx, r, cfg.Config)
		if err != nil {
			return err
		}
		routes := web.Routing{Registrars: []router.Registrar{api{}}}
		l, err := web.NewListener(cfg.HTTP.ToConfig(), routes, cfg.Middleware()...)
		if err != nil {
			return err
		}
		web.Serve(r, l, services.Log.BindContext)
		return nil
	}))
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
