// 从仓库根目录执行 go run ./examples/stream-worker，依赖 Redis。
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/redisstream"
	"github.com/hwwadmin/yomi-boot/plugin"
	redisplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/redis"
	redisstreamplugin "github.com/hwwadmin/yomi-boot/plugin/builtin/redisstream"
	"github.com/hwwadmin/yomi-boot/plugin/contract/stream"
)

type worker struct {
	consumers redisstream.Subscriptions
	handler   redisstream.Handler
}

func (w *worker) Init(_ context.Context, s plugin.Scope) error {
	w.consumers = plugin.MustGet(s, stream.Consumers)
	return nil
}

func (w *worker) Start(ctx context.Context, tasks plugin.Tasks) error {
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	return w.consumers.Subscribe(ctx, tasks, "orders", redisstream.GroupConfig{
		Stream: "orders", Group: "order-workers", Consumer: fmt.Sprintf("%s-%d", host, os.Getpid()), Start: "0",
	}, w.handler)
}

func (*worker) Close(context.Context) error { return nil }

func build(ctx context.Context, path string, handler redisstream.Handler) (*app.Runtime, error) {
	b := app.New(app.Options{ConfigPath: path})
	if err := b.Section(redisplugin.ConfigSection, redisstreamplugin.ConfigSection); err != nil {
		return nil, err
	}
	orders := plugin.Fixed("orders", plugin.Spec{
		Enabled: true, Entry: plugin.Worker,
		Requires: []plugin.Port{stream.Consumers.Port()},
		New:      func() plugin.Unit { return &worker{handler: handler} },
	})
	if err := b.Use(orders, redisstreamplugin.ConsumerDefinition(), redisplugin.ClientDefinition()); err != nil {
		return nil, err
	}
	return b.Build(ctx)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runtime, err := build(ctx, "examples/stream-worker/config.yml", func(_ context.Context, entry redisstream.Entry) redisstream.HandleResult {
		log.Printf("processed order message %s", entry.ID)
		return redisstream.HandleAck
	})
	if err != nil {
		log.Fatal(err)
	}
	if err = runtime.Run(ctx); err != nil {
		log.Fatal(err)
	}
}
