# HTTP 服务和中间件

[返回使用指南](guide.md)

## 已经有路由，怎么接入？

任何实现了 `http.Handler` 的路由都可以按[首页的快速接入](../README.md#快速接入)交给框架。监听端口只需启动一次。

## 通过标准库注册路由

标准入口创建一个 `http.ServeMux`，把 `router_prefix` 统一加在注册路径前。用 `GET /orders/{id}` 注册路径参数，通过 `r.PathValue("id")` 读取。中间件和 `AnonymousPaths` 使用带前缀的完整路径。业务处理器里的 `r.URL.Path` 已去掉前缀，原始请求地址保留在 `r.RequestURI`。日志由 `log` 配置控制。

准备好[配置文件](config.md)，在项目中实现 `Routes` 方法，再通过 `server.Wire` 注册。下面的例子增加一个 `GET /ping` 接口。

```go
type api struct{}

func (api) Routes(mux *http.ServeMux) {
    mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
        _, _ = io.WriteString(w, "pong")
    })
}

func run() error {
    routes := server.Wire(nil, func(context.Context, plugin.Scope) (server.Routing, error) {
        return server.Routing{Registrars: []router.Registrar{api{}}}, nil
    })
    return boot.Run(routes)
}
```

示例用到框架的 [boot](../boot/boot.go)、[server](../boot/server/server.go)、[plugin](../plugin) 和 [router](../component/core/router) 包。若接口需要 ID 生成器，在 `server.Wire` 第一个参数中声明，再从 `Scope` 取出并交给 `api`。见 [HTTP 完整示例](../examples/standard/main.go)。

`server.Routing` 还可以指定允许匿名访问的路径 `AnonymousPaths`、业务中间件 `Middlewares` 和响应编码器 `Encoder`。处理请求时用 `response.For(r)` 取得本次请求的编码器。

## 在响应头里添加服务名

引入 [boot/app](../boot/app) 包，把上例的 `return boot.Run(routes)` 换成下面这段代码。先注册路由和中间件，再把它们交给 `boot.Serve`。

```go
b, err := boot.New(app.Options{})
if err != nil {
    return err
}
layer := server.Middleware(250, nil, func(plugin.Scope) func(http.Handler) http.Handler {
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

| 顺序 | 100 | 200 | 300 | 400 | 500 | 600 | 700 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 插件 | `http.cors` | `http.trace` | `http.record` | `http.access` | `http.recovery` | `http.guard` | `http.token` |

上例的 `250` 排在链路标识之后、请求记录之前。要换掉现有的跨域处理，可以单独创建顺序为 `100` 的 `corsLayer`，用 `b.ReplaceImplementation("http.cors", corsLayer.New)` 替换并保留原开关。见[替换测试](../boot/middleware_test.go)。

## 要写访问日志，还是把请求记录交给业务处理？

**只写日志**时，标准预设默认开启 `log.access.enabled`。它和跨域开关 `cors.enabled` 一样，移除对应中间件前要关闭开关或移除不再使用的配置段。

**业务要消费记录**时，从下表选一行填入 `http_record`。`enabled` 控制记录服务，`middleware_enabled` 控制 HTTP 采集，默认跟随 `enabled`。`consumer.enabled` 控制是否在本进程消费远端消息。

| 用途 | `http_record` 配置 | 还需要 |
| --- | --- | --- |
| 采集后在本进程处理 | `{enabled: true, provider: memory}` | 实现 `records.Handler`，内存队列随服务一起运行 |
| 采集后发送到 Kafka | `{enabled: true, provider: kafka}` | 开启 Kafka 发布 |
| 只向 Stream 发布，业务自行写入 | `{enabled: true, middleware_enabled: false, provider: redis_stream}` | 开启 Stream 发布 |
| 独立进程消费 Kafka 记录 | `{provider: kafka, consumer: {enabled: true, group_id: audit}}` | Kafka 订阅、`base.App` 和 `records.Handler` |
| 独立进程消费 Stream 记录 | `{provider: redis_stream, consumer: {enabled: true, group_id: audit}}` | Stream 订阅、`base.App` 和 `records.Handler` |

发布和消费可以分开部署，两端使用相同的 `kafka_topic` 或 `stream`。Stream 新消费组默认读取已有记录，只想读新记录时设置 `consumer.stream_start: "$"`。

要分别替换采集、发布或消费功能，查找 `http.record`、`httprecord`、`httprecord-consumer`。自己选择插件或接入其他存储时，参考[独立消费和自定义后端示例](../plugin/builtin/httprecord/remote_test.go)和[记录格式](../component/core/accesslog/record.go)。
