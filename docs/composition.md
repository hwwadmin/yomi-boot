# 用 Go 构造函数组合应用

[返回使用指南](guide.md)

把创建对象的代码放在应用入口或 `bootstrap` 包。路由、用例和任务只接收自己使用的依赖。普通对象直接构造，需要启动或释放的对象才交给 `Runtime`。

例如，订单任务需要一个已打开的连接池。`newWorker` 接收 `*sql.DB`，返回的任务实现 `Start(context.Context, task.Group) error`。

```go
func newApp(driver, dsn string) *app.Runtime {
    return app.New(app.Options{}, func(ctx context.Context, r *app.Runtime) error {
        db, err := sql.Open(driver, dsn)
        if err != nil {
            return err
        }
        r.Manage("db", app.Hooks{
            Close: func(context.Context) error { return db.Close() },
        })
        if err := db.PingContext(ctx); err != nil {
            return err
        }
        worker := newWorker(db)
        r.Manage("orders", app.Hooks{Entry: true, Start: worker.Start})
        return nil
    })
}
```

- `newWorker(db)` 决定任务使用哪个连接池。参数数量和接口方法集由 Go 编译器检查。配置值、空指针和数据库可达性需要在启动时检查。
- `Manage` 只登记名称和生命周期回调。先登记连接池，再登记订单任务。停机时先等任务退出，再按登记逆序释放资源。名称用于定位错误和查看指标。
- 一旦取得资源就登记 `Close`。后续启动失败时，`Run` 会清理已托管的资源。构造函数返回错误之前应自行释放尚未移交的部分。
- 没有生命周期的对象可以直接传入下一个构造函数。例如，可把 `newWorker(db)` 换成 `newWorker(newOrderStore(db))`，存储对象无需登记。

运行时由 `r.Run(ctx)` 驱动。命令行服务也可调用 `boot.Serve(r)` 处理进程信号。参见[可运行的 Worker](../examples/worker/main.go)和[停机顺序和异常保护测试](../app/options_test.go)。
