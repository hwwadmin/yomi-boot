// 通过构建计划检查自定义资源的提供者。运行 go run ./examples/custom-plugin。
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var greeting = capability.Define[string]("demo.greeting")

func run(ctx context.Context) error {
	b := app.New(app.Options{AllowNoEntry: true})
	message := plugin.Value(greeting, nil, func(context.Context, plugin.Scope) (string, error) { return "hello", nil }, nil)
	if err := b.Use(plugin.Fixed("greeting", message)); err != nil {
		return err
	}
	r, err := b.Build(ctx)
	if err != nil {
		return err
	}
	fmt.Println(r.Plan().Providers[greeting.Port().Name()])
	return nil
}

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
