# HTTP 服务和中间件

[返回使用指南](guide.md)

## 已经有路由，怎么接入？

任何实现了 `http.Handler` 的路由都可以按[首页的快速接入](../README.md#快速接入)交给框架。监听端口只需启动一次。

## 通过标准库注册路由

标准入口创建一个 `http.ServeMux`，把 `router_prefix` 统一加在注册路径前。用 `GET /orders/{id}` 注册路径参数，通过 `r.PathValue("id")` 读取。中间件使用带前缀的完整路径。业务处理器里的 `r.URL.Path` 已去掉前缀，原始请求地址保留在 `r.RequestURI`。日志由 `log` 配置控制。

准备好[配置文件](config.md)，在项目中实现 `Routes` 方法，再通过 `web.Wire` 注册。下面的例子增加一个 `GET /ping` 接口。

```go
type api struct{}

func (api) Routes(mux *http.ServeMux) {
    mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
        _, _ = io.WriteString(w, "pong")
    })
}

func run() error {
    routes := web.Wire(nil, func(context.Context, plugin.Scope) (web.Routing, error) {
        return web.Routing{Registrars: []router.Registrar{api{}}}, nil
    })
    return boot.Run(routes)
}
```

示例用到框架的 [boot](../boot/boot.go)、[web](../web/server.go)、[plugin](../plugin) 和 [router](../web/router) 包。若接口需要 ID 生成器，在 `web.Wire` 第一个参数中声明，再从 `Scope` 取出并交给 `api`。见 [HTTP 完整示例](../examples/standard/main.go)。

`web.Routing` 还可以指定业务中间件 `Middlewares` 和响应编码器 `Encoder`。处理请求时用 `response.For(r)` 取得本次请求的编码器。

## 在响应头里添加服务名

引入 [app](../app) 包，把上例的 `return boot.Run(routes)` 换成下面这段代码。先注册路由和中间件，再把它们交给 `boot.Serve`。

```go
b, err := boot.New(app.Options{})
if err != nil {
    return err
}
layer := web.Middleware(250, nil, func(plugin.Scope) func(http.Handler) http.Handler {
    return func(next http.Handler) http.Handler {
        return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            w.Header().Set("X-Service", "orders")
            next.ServeHTTP(w, r)
        })
    }
})
if err := b.Use(routes, plugin.Fixed("orders.header", layer)); err != nil {
    return err
}
return boot.Serve(b)
```

框架先设置响应编码器，再按数字从小到大执行启用的中间件。数字相同就按初始化顺序执行。最后才执行 `Routing.Middlewares`。

| 顺序 | 100 | 200 | 400 | 500 | 600 |
| --- | --- | --- | --- | --- | --- |
| 插件 | `http.cors` | `http.trace` | `http.access` | `http.recovery` | `http.guard` |

标准预设默认开启访问日志和跨域中间件。若要移除，请同步关闭 `log.access.enabled` 或 `cors.enabled`。上例的 `250` 在链路标识之后、访问日志之前执行。

自定义中间件通过 `web.Middleware` 向 `web.Layers` 注册。只需要托管原有路由时，可直接提供 `httpserver.Handler`，参见[最小示例](../examples/minimal-http/main.go)。
