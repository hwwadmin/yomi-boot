# 健康检查和故障排查

[返回使用指南](guide.md)

先看问题发生在哪一步。构建时报错，直接看 `b.Build(ctx)` 返回的错误。构建成功后，`r.Plan()` 能告诉你选了哪些插件，`r.Snapshot()` 能告诉你它们现在的状态。

## 插件没有生效，先查什么？

| 现象 | 从哪里查 |
| --- | --- |
| 配置不对、依赖缺失或冲突 | 用 `errors.Is` 区分 `app.ErrConfig`、`app.ErrMissing` 和 `app.ErrConflict`。核对开关、插件 ID、接口名称和 Go 类型 |
| 插件没有运行 | 查 `Plan().Skipped` 的原因，再看 `Steps` 中的 `ActivatedBy`（生效的开关）、`MatchedBy`（满足的条件）和 `RequestedBy`（谁需要它） |
| 不知道某项功能由谁提供 | 查 `Plan().Providers`。一组中间件可能来自多个插件，查 `Contributors` |
| 启动失败或任务意外退出 | 查 `Snapshot().History` 和 `TaskDetails`。用 `errors.As` 读取 [app.LifecycleError](../boot/app/errors.go) 的插件 ID、阶段和原因 |

## 为什么服务在运行，却显示未就绪？

`Ready` 表示应用是否就绪，`Admitting` 表示现在是否接收新业务。例如缓存暂时不可用，订单服务仍可以查数据库。这时可以让服务显示未就绪，同时继续处理请求。

默认不做周期探测。假设项目已经启用了数据库和 Redis，可以把下面的选项传给 `app.New` 或 `boot.New`。应用每 15 秒检查一次，单次最多等待 3 秒。

```go
opts := app.Options{
    HealthInterval: 15 * time.Second,
    HealthTimeout:  3 * time.Second,
    HealthPolicies: map[string]app.HealthPolicy{
        "db":    app.Critical,
        "redis": app.Degradable,
    },
    PauseOnCriticalFailure: true,
}
```

| 策略 | 第一次检查失败 | 运行中检查失败 |
| --- | --- | --- |
| `Critical` | 中止启动并清理 | 标为未就绪。上例还会暂停新业务，直到所有关键组件恢复 |
| `Degradable` | 允许启动，标为未就绪 | 继续接收业务，标记降级 |
| `Informational` | 只记录结果 | 只记录结果 |

暂停时 HTTP 返回 503，后台消费者等待恢复，已开始的工作继续执行。`Snapshot().Health` 记录每个插件的错误和上次成功时间。

只给已启用且实现 `plugin.HealthChecker` 的插件设置策略。`HealthInterval` 为零时，只检查显式指定的插件。降级插件首次失败后每秒复查，恢复即停止。设为正值时，所有支持探测的插件都会参与，未指定策略的默认允许降级。

## 停机慢，怎样找到卡住的任务？

1. 看 `Shutdown.Stages`，找出耗时长的阶段和剩余时间。
2. 看 `Inflight`、`TaskDetails` 和 `Health`，检查未完成的请求、后台任务和健康检查。
3. 看 `Resources` 和 `Blockers`。例如订单消费者还在运行时，依赖路径会显示哪个消费者使数据库连接无法释放。

同一个插件同时最多执行一次健康检查。探测超时后要等它实际返回才能开始下一次。若它报告 `plugin.ErrBusy`，任何策略都会触发[资源保护和停机](lifecycle.md)。

`History` 中的 `interrupted` 表示框架中断了等待。稍后才返回的结果会多一条 `.late` 记录，原始超时仍保留。要在运行中接收阶段通知，可设置 `app.Options.Observer`。回调太慢会丢事件，可查 `DroppedEvents`。

## 怎样接入 Prometheus？

在自己的监控接口调用 `metrics.WritePrometheus(w, r.Snapshot())`，检查返回的错误。框架负责输出文本，监听地址和访问权限由项目设置。

| 关注的问题 | 常用指标 |
| --- | --- |
| 能否接收请求 | `app_ready`、`app_admitting`、`app_degraded` |
| 哪个组件不健康 | `plugin_healthy`、`plugin_probe_timeouts_total`、`plugin_last_healthy_timestamp_seconds` |
| 哪些任务还没结束 | `app_inflight`、`app_tasks`、`plugin_probe_running` |
| 停机花了多久 | `shutdown_duration_seconds`、`shutdown_stage_duration_seconds`、`shutdown_unfinished_total` |
| 消息是否积压或重试 | `outbox_oldest_pending_seconds`、`consumer_retries_total` |
| 是否丢记录、丢锁或等待数据库连接 | `http_record_dropped_total`、`lock_losses_total`、`db_pool_wait_seconds_total` |

完整指标和标签见 [Prometheus 导出代码](../boot/metrics/prometheus.go)。更多状态字段见[应用快照](../boot/app/runtime.go)和[插件计划](../boot/app/plan.go)。

## 如何在本地验证？

在仓库根目录运行下面的示例，按 Ctrl+C 停止。想先检查插件和示例代码，可以运行 `go test ./boot/app ./plugin ./examples`。

| 示例 | 命令 | 预期结果 |
| --- | --- | --- |
| [标准库 HTTP](../examples/minimal-http/main.go) | `go run ./examples/minimal-http` | 访问 `http://127.0.0.1:8080/health` 返回 204 |
| [HTTP 服务](../examples/standard/main.go) | `go run ./examples/standard` | 访问 `http://127.0.0.1:8081/id` 返回自增 ID |
| [后台任务](../examples/worker/main.go) | `go run ./examples/worker` | 每秒输出一次 `tick` |
| [Stream 消费者](workers.md#用测试消息确认接入) | `go run ./examples/stream-worker` | 需要专用的 Redis 测试库，收到消息后输出消息 ID |

完整集成测试需要 Docker。运行 `go test -p 2 -count=1 ./...` 执行全量测试，用 `go vet ./...` 和 `golangci-lint run ./...` 做静态检查。
