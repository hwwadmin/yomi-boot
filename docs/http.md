# HTTP 服务和中间件

[返回使用指南](guide.md)

## 已经有路由，怎么接入？

任何实现了 `http.Handler` 的路由都可以按[首页的快速接入](../README.md#快速接入)交给框架。监听端口只需启动一次。

## 通过标准库注册路由

标准入口创建一个 `http.ServeMux`，把 `router_prefix` 统一加在注册路径前。用 `GET /orders/{id}` 注册路径参数，通过 `r.PathValue("id")` 读取。中间件使用带前缀的完整路径，鉴权时可通过 `httputil.Route(r)` 获取匹配的路由模板。业务处理器里的 `r.URL.Path` 已去掉前缀，原始请求地址保留在 `r.RequestURI`。日志由 `log` 配置控制。

准备好[配置文件](config.md)，实现 `Routes` 方法，把路由直接传入 `web.NewListener`。

```go
type api struct{}

func (api) Routes(register func(string, http.HandlerFunc)) {
    register("GET /ping", func(w http.ResponseWriter, r *http.Request) {
        _, _ = io.WriteString(w, "pong")
    })
}

func run() error {
    var cfg boot.Config
    if err := config.Load("", cfg.Sections()...); err != nil {
        return err
    }
    return boot.Serve(app.New(app.Options{}, func(ctx context.Context, r *app.Runtime) error {
        services, err := base.Open(ctx, r, cfg.Config)
        if err != nil {
            return err
        }
        routes := web.Routing{Registrars: []router.Registrar{api{}}}
        listener, err := web.NewListener(cfg.HTTP.ToConfig(), routes, cfg.Middleware()...)
        if err != nil {
            return err
        }
        web.Serve(r, listener, services.Log.BindContext)
        return nil
    }))
}
```

需要业务依赖时，在这里调用具体构造函数，例如 `newAPI(store)`。先打开连接池和写入队列，最后用 `web.Serve` 托管监听器。见 [HTTP 完整示例](../examples/standard/main.go)和[资源释放顺序](composition.md)。

## 中间件按什么顺序执行？

`web.NewListener` 先设置 `Routing.Encoder`，再执行传入的中间件，最后执行 `Routing.Middlewares`。用 `response.For(r)` 取得请求的编码器。

[标准中间件](../boot/middleware.go)按顺序包含跨域、链路追踪、传给 `cfg.Middleware` 的附加中间件、访问日志、异常恢复和请求保护。`cors.enabled` 和 `log.access.enabled` 控制跨域和访问日志。鉴权可以追加在请求保护之后。

自行组合时，导入 [`github.com/hwwadmin/yomi-boot/web/middleware`](../web/middleware) 包，按需调用 `middleware.CORS`、`middleware.Trace`、`middleware.AccessLog`、`middleware.Recovery` 和 `middleware.Guard`。使用 `cfg.Middleware()` 的服务无需重复添加。

例如，需要在链路追踪后、访问日志前添加服务名时，将上例的 `cfg.Middleware()` 改为 `cfg.Middleware(serviceHeader)`。

```go
func serviceHeader(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("X-Service", "orders")
        next.ServeHTTP(w, r)
    })
}
```
