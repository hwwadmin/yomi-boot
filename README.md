# yomi-boot

Go 应用启动与基础设施库。业务代码通过构造函数接收依赖，应用在启动前选择插件和配置，在一个运行时内统一管理 HTTP、消息、轮询与资源释放。

## 从示例开始

在仓库根目录执行下列任一命令。各示例均可用 Ctrl+C 停止。

| 入口 | 运行命令 | 可观察行为 |
| --- | --- | --- |
| [纯 Worker](examples/worker/main.go) | `go run ./examples/worker` | 每秒处理一次任务，无需 HTTP 或 YAML |
| [Redis Stream Worker](examples/stream-worker/main.go) | `go run ./examples/stream-worker` | 只装配 Redis 客户端、Stream 订阅和订单消费者，不创建发布工作池，按消息 ID 记录并确认，无需 Gin、GORM 或 Kafka |
| [标准库 HTTP](examples/minimal-http/main.go) | `go run ./examples/minimal-http` | `GET http://127.0.0.1:8080/health` 返回 204 |
| [标准 Gin 预设](examples/standard/main.go) | `go run ./examples/standard` | `GET http://127.0.0.1:8081/id` 返回本地自增 ID，演示替换雪花 ID 及移除原配置段 |

Stream 示例默认连接 `127.0.0.1:6379` 的 0 号数据库，可用 `YOMI_REDIS_ADDR` 和 `YOMI_REDIS_DB` 覆盖。在独立测试库中执行 `XADD demo:orders * payload hello` 可观察消费，`XPENDING demo:orders order-workers` 可核对待确认数。处理器会确认该组已有消息，请使用专用测试流。

标准示例中的计数器只适用于单进程演示。实际使用雪花 ID 时请保留内置提供者并为每个实例指定唯一的 `snowflake.worker_id`。

## 选择和替换插件

- 精简应用从 [app.New](boot/app/builder.go) 开始。用 `Section` 登记配置段工厂，`Use` 添加定义，`Replace` 按相同 ID 替换，`Remove` 移除。不要引入不需要的插件包。
- [boot.New](boot/boot.go) 预装 [基础设施定义](plugin/builtin/plugins.go)、配置段、[独立的中间件定义](boot/middleware.go)、Gin 引擎和 HTTP 监听。业务用 `server.Wire` 声明依赖，返回路由、中间件和匿名路径，再调用 `boot.Serve(b)`。无需定制清单时可用 `boot.Run(defs...)`。
- `app.Options.ConfigPath` 指定配置文件。注册了配置段且未指定路径时读取 `config/<YOMI_CONFIG>.yml`，环境名默认 `dev`。精简应用没有配置段和路径时不读文件。未知根段和结构体内的未知字段均报错。环境变量按标量展开，字符串列表可以用 YAML 数组，或使用逗号分隔的环境变量值。
- `Remove` 只移除定义。配置段没有使用者后可调用 `RemoveSection` 并删除对应 YAML。`plugin.Configured` 默认以 `<段名>.enabled` 为启用键，用 `ActivatedBy("kafka.publisher_enabled")` 指定其他键，用 `ActivatedBy()` 表示只读取配置。`Build` 会拒绝显式启用却已移除最后一个负责该开关的定义。共享段里的其他字段不会触发这项检查。
- `Build(ctx)` 冻结清单，按配置决定启用项，检查缺失、冲突、类型和循环依赖，生成稳定顺序。此时不创建实例、不连接外部服务。`r.Plan()` 返回独立快照，列出单提供者、分组贡献者、条件约束、依赖类型、入口类型、跳过原因、降级实现和各阶段预算。`CloseOrder` 给出满足依赖关系的一种关闭顺序。修改配置后构建新的 Builder。
- `plugin.Fixed` 不复制配置。`plugin.Configured` 只接收单段副本。跨段选择可设置 `Definition.Sections`，例如 `[]string{"app", "http"}`。空切片不注入配置，`nil` 允许读取整份独立副本。`Config.Supplied` 支持根段和叶子路径。验证器与决策函数发生 panic 时返回 `app.ErrConfig`。

[能力契约](plugin/contract) 使用名称和 Go 类型共同标识。`Requires` 声明必需项，`Optional` 允许提供者缺席，有提供者时仍按依赖排序。`After` 只约束启动顺序，`CloseBefore` 只约束释放顺序。两者均不授予读取权限、不传递上下文、不保护资源。`Build` 分别检查启动图和关闭图中的环。使用其他插件的资源时必须声明能力依赖。`Constraint{IfPresent: a, Require: b}` 表示发布 `a` 的插件必须同时发布 `b`，`b` 要列入 `Requires` 或 `Optional`。每个 `Init` 只可读取已声明的能力，输出全部有效后才一起发布。不要将 `Scope` 保存到业务对象。简单的单输出资源可用 [plugin.Value](plugin/resource.go)，借用资源的 `closeFn` 传 `nil`。

### 内置能力的替换边界

| 插件 ID | 如何裁剪或替换 |
| --- | --- |
| `app`、`timezone` | 分别提供应用信息与时区。内置日志依赖两者，可单独替换 `timezone` |
| `redis`、`redis-service`、`redis-lock` | `redis` 创建并关闭连接池。服务和锁工厂独立借用客户端。更换锁实现时只需替换 `redis-lock` 并提供 `cache.Locks` |
| `redisstream-publisher`、`redisstream-consumer` | 共享 `redis_stream.enabled`，可单独移除任一侧。[纯订阅示例](examples/stream-worker/main.go) 直接选择 `ConsumerDefinition` |
| `event-publisher`、`event-receiver`、`event-scheduler` | 分别负责写发件箱、事务收件和后台投递、重投与清理。只写发件箱的进程可移除调度器，此时须由其他进程负责投递 |
| `db`、`tx` | 自带连接池时可分别替换两者，用 [dbplugin.LocalTx](plugin/builtin/db/tx_plugin.go) 从借入的根句柄构造执行器 |

| 应用选择 | 依赖与行为 |
| --- | --- |
| Token、限流 | `tokens.Service` 依赖 Redis 服务和锁。普通限流可取 `ratelimit.Limit`，强制要求实际限流时取 `ratelimit.Enforced` |
| Event 后台调度 | Outbox 投递需要 `broker.Confirmed`，Kafka 无确认模式无法满足。`event.inbox_replay` 默认 `auto`，无发布者时仅保存死信，存在发布者时要求支持确认。`required` 强制要求确认能力，`off` 只关闭 Inbox 重投，Outbox 仍须确认 |
| HTTP 记录 | 生产与消费契约定义在 [accesslog](component/core/accesslog/record.go)。内存模式要求 `records.Handler`。Kafka 和 Stream 在只发布时无需处理器，开启本地消费后需对应订阅能力 |
| 事务 | [tx.Require](component/common/db/tx/context.go) 要求相同根句柄绑定的实际事务。必须原子提交的写入使用它，普通查询可用 `tx.Exec` |

## 组合 HTTP 中间件

`plugin.DefineGroup[T]` 允许多个插件各发布一个同类型的值。`plugin.Contribute` 在 Init 时提交贡献，消费者用 `plugin.Collect` 按初始化顺序取得独立切片。普通 `plugin.Define` 仍要求提供者唯一。

[server.Engine](boot/server/server.go) 必需路由和 HTTP 配置，可选依赖 `server.Layers`。标准预设先绑定响应编码器，再按 Order 升序执行各层，同序保持初始化顺序，最后执行 `Routing.Middlewares`。内置层依次为 `http.cors` 100、`http.trace` 200、`http.record` 300、`http.access` 400、`http.recovery` 500、`http.guard` 600、`http.token` 700。下面的插件在链路标识之后执行。

```go
layer := server.Middleware(250, nil, func(plugin.Scope) gin.HandlerFunc {
    return func(c *gin.Context) {
        c.Header("X-Service", "orders")
        c.Next()
    }
})
if err := b.Use(plugin.Fixed("orders.header", layer)); err != nil {
    return err
}
```

移除 Token 时调用 `Remove("token")` 和 `RemoveSection("token")`，移除记录服务使用 `Remove("httprecord")` 和 `RemoveSection("http_record")`。删除对应 YAML 后，关联中间件会跳过。单独移除 `cors` 段也会跳过 CORS。`log.access.enabled=false` 会跳过 `http.access`。仅设置 `http.port` 时可独立移除 `http.guard` 或 `http.listen`。保留且显式启用的配置仍会触发一致性校验。

## 实例隔离

标准预设为每个应用创建独立的日志、时区、脱敏服务和响应编码器。并存的应用应使用不同的监听地址和日志目录。应用时区通过 `base.Location` 获取，框架不修改 `time.Local`。

- 在 `server.Wire` 返回值中设置 `server.Routing.Encoder`。独立 Gin 引擎可使用 `response.Middleware(enc)`。响应和访问记录均通过 `response.For(c)` 取得请求的编码器，默认使用 `response.DefaultEncoder{}`。
- 用 `logger.Info(ctx, ...)` 等带上下文的方法写日志。绑定器通过 `plugin.Key[plugin.ContextBinder]` 发布。`Definition.Context` 声明可选绑定。`Replace` 时 `nil` 继承原绑定，非空列表覆盖，显式空切片清除直接绑定。运行时沿资源依赖传递绑定，同一能力只绑定一次。标准 HTTP 请求和声明日志依赖的任务继承实例上下文。自定义任务需要实例日志时声明 `base.Log.Port()`。`WithoutCtx` 系列使用独立组件的进程默认日志。
- Gin 适配在 [ginlog](component/core/logger/ginlog) 和 [gintrace](component/core/traceid/gintrace) 中。Worker 可直接使用 `logger`、`traceid` 和按需选择的基础设施插件。

自定义日志输出端实现 [logger.Sink](component/core/logger/sink.go)。以下写法将同一实例的业务日志和访问日志交给 `sink`，保留脱敏和链路标识。输出端需要并发安全，若由插件持有，须在释放回调里冲刷并关闭。

```go
logDef := plugin.Fixed("logger", plugin.Value(base.Log, []plugin.Port{base.Masking.Port()},
    func(_ context.Context, s plugin.Scope) (plugin.ContextBinder, error) {
        return logger.Binding{Sink: sink, Masking: plugin.MustGet(s, base.Masking)}, nil
    }, nil))
if err := b.Replace("logger", logDef); err != nil {
    return err
}
```

## 生命周期

1. `Run(ctx)` 按依赖顺序依次完成所有 `Init`、`Start`、`Check`。`Init` 失败的实例也会进入清理。`Start` 中同步验证监听端口，通过 `Tasks.Serve` 登记常驻服务，通过 `Tasks.Loop` 登记就绪后才会执行的循环。
2. 所有检查成功后统一放行。Kafka 与 Redis Stream 在 `Start` 中向共享管理器预留订阅 ID，重名会中止启动并回收预留项。自建消费者可在 `Tasks.Serve` 中用 `task.WaitReady(w.Intake, tasks.Ready())` 等待放行，启动回滚时也须释放已预留资源。HTTP 在放行前返回 503。每次业务处理前调用 `Work.Admit()`，失败时停止领取，成功时在处理、提交或确认完成后调用返回的 `done`。需长期保留的任务不能绑定短期启动上下文。
3. 父上下文取消、`RequestStop` 或常驻任务异常退出都会关闭准入并取消 `Work.Intake`。等待在途工作并执行 `Drain`，之后取消 `Work.Active`，执行 `Stop`、等待任务退出，最后执行 `Close`。每一阶段先处理下游，再处理上游，无关分支并行清理。HTTP 升级连接与自建子协程需由所属插件登记并等待退出。
4. 默认启动限时 30 秒，停机共 20 秒，`StopReserve` 和 `CloseReserve` 默认各预留总预算的四分之一。`Wait(ctx)` 可重复等待，取消等待不会打断清理。失败时用 `errors.Is/As` 读取 [错误分类和节点](boot/app/errors.go)，`r.Snapshot()` 可查阶段、任务数、在途数和占用链。观察回调走有界队列，繁忙时可能丢弃事件。
5. 进入停机后，只有所有分支都为 `context.Canceled` 的任务退出错误会被忽略。与取消合并的提交失败仍会使 `Run` 返回错误。确认已退出但冲刷失败时，`Stop` 和 `Close` 应返回普通错误，清理会继续。
6. `Stop` 或 `Close` 主动报告 `plugin.ErrBusy`、发生 panic 或未在宿主期限内完成时，运行时保留该节点及其资源依赖，`Run` 返回 `app.ErrBusy`。已返回的内部请求超时作为普通错误上报。常驻任务报告的占用一直保留。只有 `Drain` 单独返回的占用，才允许由显式 `Stop` 成功且所有任务和在途工作退出后解除。宿主应记录未释放资源并退出。Go 无法强制回收忽略取消的协程。

托管轮询在等待锁和重试时使用 `Work.Intake`。取得执行锁后才申请准入。停机时若准入失败则归还两把锁。已准入的任务使用 `Work.Active`，解锁后释放在途计数。

托管 Stream 的实际阻塞读取时长取配置、距离下一次认领的时间和 `Plan.Budget.MaxIntakeBlock` 的最小值。宿主上限为停机总时长扣除 `CloseReserve` 后的三分之一，低于 100 毫秒时使用非阻塞读取和可取消的短等待。消费插件显式配置的 `block_ms` 达到或超过停机时长减去 `CloseReserve` 时，`Build` 会拒绝该配置。

Kafka 和 Redis Stream 通过 `Sender` 提供发送能力，发布插件独占排空和关闭权限。异步入队成功只表示接受任务。`Drain(ctx)` 拒绝新异步任务，等待已入队发送结束。发布队列与 Outbox 发送池使用应用传入的排空截止时间。到期时取消任务并上报超时，等待实际退出后才允许释放依赖。`Close` 再关闭同步发布端。独立创建 Stream 组件时使用 `redisstream.NewComponents(ctx, cfg, client)`，调用方负责关闭组件和借出的 Redis 客户端。

Outbox 采用至少一次投递。发送确认后若回写重试依然失败，任务返回错误，保留本轮认领供超时恢复。补发时可能出现重复消息，消费者需要按事件 ID 去重。Inbox 将去重记录与业务写入放在同一事务中。

## 诊断与指标

`app.Options.Observer` 可接收阶段、状态、耗时和错误。`r.Snapshot()` 提供就绪状态、阶段历史、在途数、任务数、未退出的依赖链、观察事件丢弃数和组件统计。`TaskDetails` 记录每个任务的名称、状态、起止时间和失败原因。`History` 记录钩子的开始时间、耗时及错误分类。`Outcome` 区分已返回、尚未开始、执行中被中断和等待超时。`Blockers` 记录阻塞源、阶段、原因和资源路径。通过 `errors.AsType[*app.PanicError](err)` 可读取 panic 栈。观察者不应永久阻塞。

运行期探测默认关闭。设置 `app.Options{HealthInterval: 15*time.Second, HealthTimeout: 3*time.Second}` 后，运行时周期调用实现 `plugin.HealthChecker` 的节点。内置 DB 与 Redis 客户端支持此检查。每个节点最多一个探针在执行，超时会立即报告降级，等探针实际退出才允许下次检查。停机时仍未退出的探针会保护依赖。`Snapshot.Health` 保留每个节点的最近一次结果，失败时 `Degraded=true`、`Ready=false`，全部恢复后重新就绪。降级期间应用保持运行，不主动关闭业务准入。

通过 `metrics.WritePrometheus(w, r.Snapshot())` [导出单个应用的 Prometheus 文本](boot/metrics/prometheus.go)。接入方自行选择运维监听和访问控制。指标不包含消息 ID、原始错误或连接配置。

| 指标 | 统计口径 |
| --- | --- |
| `app_ready`、`app_degraded`、`plugin_healthy` | 应用就绪状态、是否存在探测失败、各节点最近一次探测结果 |
| `app_inflight`、`app_tasks` | 每个插件尚未释放的准入数、尚未退出的任务数 |
| `plugin_phase_duration_seconds`、`plugin_phase_failures_total` | 每个插件钩子的耗时和失败次数 |
| `shutdown_unfinished_total`、`observer_dropped_total` | 无法确认安全退出的节点数、观察队列丢弃数 |
| `outbox_oldest_pending_seconds` | 最近一次成功抓取时最老待发送记录已等待的秒数。空批次归零 |
| `consumer_retries_total` | Kafka 已进入重试退避的次数、Stream 投递次数大于 1 的处理次数，按传输类型区分 |
| `http_record_dropped_total` | 内存队列拒绝入队数、强停时仍在队列中的丢弃数 |
| `lock_losses_total` | 已确认丢失的持锁轮次，每次持锁最多计一次 |
| `db_pool_wait_total`、`db_pool_wait_seconds_total` | 内置主连接池累计等待次数和总等待秒数 |

## 验证

```sh
go test -p 2 -count=1 ./...
go vet ./...
golangci-lint run ./...
```

全量集成测试依赖 Docker。仅验证插件编排和精简入口的依赖边界可运行 `go test ./boot/app ./plugin ./examples`。

## 中间件推荐适配版本

以下为业务工程对接本库时的**运行侧基础设施推荐适配版本**（非 Go 客户端库版本）。按需启用，未用到的中间件无需部署。Docker 镜像 tag 均为已发布的具体版本，不要用 `latest`。

| 中间件 | 推荐适配版本 | Docker 镜像 |
|--------|--------------|-------------|
| MySQL | **8.4 LTS**（`8.4.11`） | `mysql:8.4.11` |
| Redis | **7.4**（`7.4.11`） | `redis:7.4.11` |
| Kafka | **Apache Kafka 4.2.2** | `apache/kafka:4.2.2`（Confluent 版 `confluentinc/cp-kafka:8.2.4`） |
| PostgreSQL | **16.15** | `postgres:16-alpine` |
| RustFS | **1.0.1** | `rustfs/rustfs:1.0.1` |

> 分布式能力见 [yomi-boot-cloud](https://github.com/hwwadmin/yomi-boot-cloud)。

升级前请查看[数据库迁移与调用方变更](sql/UPGRADE.md)，特别留意 Redis Stream 的保留策略、Kafka 事件发布确认和 HTTP 就绪行为。

## 许可证

本项目采用 [Apache License 2.0](./LICENSE) 开源许可。
