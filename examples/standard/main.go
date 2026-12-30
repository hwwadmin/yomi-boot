// 从仓库根目录运行 go run ./examples/standard，访问 http://127.0.0.1:8081/hello。
package main

import (
	"context"
	"log"
	"net/http"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/boot"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/web"
	"github.com/hwwadmin/yomi-boot/web/handler"
	"github.com/hwwadmin/yomi-boot/web/router"
)

type api struct{}

func (api) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, r *http.Request) { handler.WriteSuccess(w, r, "hello") })
}

func run() error {
	b, err := boot.New(app.Options{ConfigPath: "examples/standard/config.yml"})
	if err != nil {
		return err
	}
	if err = b.Use(web.Wire(nil, func(context.Context, plugin.Scope) (web.Routing, error) {
		return web.Routing{Registrars: []router.Registrar{api{}}}, nil
	})); err != nil {
		return err
	}
	return boot.Serve(b)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
