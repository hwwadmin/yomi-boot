# yomi-boot

yomi-boot 是一个 Go 应用框架，适合开发 HTTP 服务、后台任务和消息消费者。它负责启动服务、管理任务，并在程序退出时释放资源。数据库、Redis、Kafka 等组件可以按需接入。

## 快速接入

项目需要 Go 1.26 或更高版本。在项目的 `go.mod` 所在目录添加依赖。

```sh
go get github.com/hwwadmin/yomi-boot/boot/app@master
```

以 HTTP 服务为例，保留项目原有的路由和业务代码，将服务的启动和关闭交给 yomi-boot。

1. 将 [HTTP 示例](examples/minimal-http/main.go) 中的 `run` 函数和相关导入复制到项目入口，改成项目的监听地址。
2. 在同一个包里添加 `handler`，把 `newRouter()` 换成项目创建路由的函数。这里可以直接返回标准库的 `*http.ServeMux` 或其他实现了 `http.Handler` 的路由。

   ```go
   func handler(context.Context, plugin.Scope) (http.Handler, error) {
       return newRouter(), nil
   }
   ```

3. 在 `main` 中用 `run(ctx)` 替换原来的 `http.ListenAndServe` 或 `router.Run()`。应用退出时取消 `ctx`，框架会停止接收新请求，并在停机时限内等待当前请求完成。

更多示例见 [HTTP 服务](examples/standard/main.go)、[后台任务](examples/worker/main.go) 和 [Redis Stream 消费者](examples/stream-worker/main.go)。

[标准库迁移说明](docs/stdlib.md) · [使用指南](docs/guide.md) · [Apache 2.0 许可证](LICENSE)
