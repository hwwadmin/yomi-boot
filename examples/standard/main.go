// 从仓库根目录运行 go run ./examples/standard，访问 http://127.0.0.1:8081/id。
package main

import (
	"context"
	"log"
	"net/http"
	"sync/atomic"

	"github.com/hwwadmin/yomi-boot/boot"
	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/boot/server"
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/component/core/router"
	"github.com/hwwadmin/yomi-boot/component/core/utils/httputil"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/ids"
)

// 仅用于本地演示。每次重启从零计数，不可用于持久化或多实例部署。
type counter struct{ value atomic.Int64 }

func (c *counter) NextID() (int64, error) { return c.value.Add(1), nil }

type api struct{ ids snowflake.Generator }

func (a api) Routes(group *http.ServeMux) {
	group.HandleFunc("GET /id", func(w http.ResponseWriter, req *http.Request) {
		id, err := a.ids.NextID()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		httputil.JSON(w, http.StatusOK, map[string]any{"id": id})
	})
}

func wire(_ context.Context, s plugin.Scope) (server.Routing, error) {
	return server.Routing{Registrars: []router.Registrar{api{ids: plugin.MustGet(s, ids.Primary)}}}, nil
}

func run() error {
	b, err := boot.New(app.Options{ConfigPath: "examples/standard/config.yml"})
	if err != nil {
		return err
	}
	local := plugin.Value(ids.Primary, nil, func(context.Context, plugin.Scope) (snowflake.Generator, error) { return &counter{}, nil }, nil)
	if err = b.Replace("snowflake", plugin.Fixed("snowflake", local)); err != nil {
		return err
	}
	if err = b.RemoveSection("snowflake"); err != nil {
		return err
	}
	if err = b.Use(server.Wire([]plugin.Port{ids.Primary.Port()}, wire)); err != nil {
		return err
	}
	return boot.Serve(b)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
