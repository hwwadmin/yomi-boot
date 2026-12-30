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

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/web/httpserver"
)

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return mux
}

func run(ctx context.Context) error {
	return app.New(app.Options{}, func(_ context.Context, r *app.Runtime) error {
		l := &httpserver.Listener{Server: &http.Server{Addr: "127.0.0.1:8080", Handler: handler(), ReadHeaderTimeout: 5 * time.Second}}
		r.Manage("http", app.Hooks{Entry: true, Start: l.Start, Drain: l.Drain, Stop: l.Stop, Close: l.Close})
		return nil
	}).Run(ctx)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
