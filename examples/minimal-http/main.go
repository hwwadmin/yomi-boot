// 从仓库根目录运行 go run ./examples/minimal-http，访问 http://127.0.0.1:8080/health。
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/transport/httpserver"
	"github.com/hwwadmin/yomi-boot/plugin"
)

func handler(context.Context, plugin.Scope) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return mux, nil
}

func run(ctx context.Context) error {
	b := app.New(app.Options{})
	if err := b.Use(
		httpserver.Definition(func() *http.Server { return &http.Server{Addr: "127.0.0.1:8080", ReadHeaderTimeout: 5 * time.Second} }),
		plugin.Fixed("routes", plugin.Value(httpserver.Handler, nil, handler, nil)),
	); err != nil {
		return err
	}
	r, err := b.Build(ctx)
	if err != nil {
		return err
	}
	return r.Run(ctx)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
