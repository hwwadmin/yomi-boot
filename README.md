# yomi-boot

Go 应用启动与基础设施库。业务代码通过构造函数接收依赖，应用在启动前选择插件和配置，在一个运行时内统一管理 HTTP、消息、轮询与资源释放。

## 从示例开始

在仓库根目录执行下列任一命令。各示例均可用 Ctrl+C 停止。

| 入口 | 运行命令 | 可观察行为 |
| --- | --- | --- |
| [纯 Worker](examples/worker/main.go) | `go run ./examples/worker` | 每秒处理一次任务，无需 HTTP 或 YAML |
| [Redis Stream Worker](examples/stream-worker/main.go) | `go run ./examples/stream-worker` | 只装配 Redis、Stream 和订单消费者，按消息 ID 记录并确认，无需 Gin、GORM 或 Kafka |
| [标准库 HTTP](examples/minimal-http/main.go) | `go run ./examples/minimal-http` | `GET http://127.0.0.1:8080/health` 返回 204 |
| [标准 Gin 预设](examples/standard/main.go) | `go run ./examples/standard` | `GET http://127.0.0.1:8081/id` 返回本地自增 ID，演示替换雪花 ID 及移除原配置段 |

Stream 示例默认连接 `127.0.0.1:6379` 的 0 号数据库，可用 `YOMI_REDIS_ADDR` 和 `YOMI_REDIS_DB` 覆盖。在独立测试库中执行 `XADD demo:orders * payload hello` 可观察消费，`XPENDING demo:orders order-workers` 可核对待确认数。处理器会确认该组已有消息，请使用专用测试流。

标准示例中的计数器只适用于单进程演示。实际使用雪花 ID 时请保留内置提供者并为每个实例指定唯一的 `snowflake.worker_id`。

## 选择和替换插件

- 精简应用从 [app.New](boot/app/builder.go) 开始。用 `Section` 登记配置段工厂，`Use` 添加定义，`Replace` 按相同 ID 替换，`Remove` 移除。不要引入不需要的插件包。
- [boot.New](boot/boot.go) 预装 [17 个基础设施定义](plugin/builtin/plugins.go)、配置段、Gin 引擎和 HTTP 监听。业务用 `server.Wire` 声明依赖，返回路由、中间件和匿名路径，再调用 `boot.Serve(b)`。无需定制清单时可用 `boot.Run(defs...)`。
- `app.Options.ConfigPath` 指定配置文件。注册了配置段且未指定路径时读取 `config/<YOMI_CONFIG>.yml`，环境名默认 `dev`。精简应用没有配置段和路径时不读文件。未知根段和结构体内的未知字段均报错。环境变量按标量展开，字符串列表可以用 YAML 数组，或使用逗号分隔的环境变量值。
- 插件和配置分开管理。Kafka 发布、消费共用一段配置。用 `Remove` 移除插件后，`Build` 会拒绝仍显式启用该插件的配置。配置段可由其他插件继续使用，完全不用时调用 `RemoveSection` 并删除对应 YAML。内置 DB 与事务均受 `db.enabled` 控制。自带连接池时可分别替换 `db` 和 `tx`，用 [dbplugin.LocalTx](plugin/builtin/db/tx_plugin.go) 从借入的根句柄构造执行器。
- `Build(ctx)` 冻结清单，按配置决定启用项，检查缺失、冲突、类型和循环依赖，生成稳定顺序。此时不创建实例、不连接外部服务。`r.Plan()` 返回独立快照，列出能力提供者、依赖类型、入口类型、跳过原因、降级实现、逆序关闭清单和各阶段预算。修改配置后构建新的 Builder。

[能力契约](plugin/contract) 使用名称和 Go 类型共同标识。`Requires` 声明必需项，`Optional` 允许提供者缺席，有提供者时仍按依赖排序。`After` 只约束顺序，不授予读取权限。每个 `Init` 只可读取已声明的能力，输出全部有效后才一起发布。不要将 `Scope` 保存到业务对象。简单的单输出资源可用 [plugin.Value](plugin/resource.go)，借用资源的 `closeFn` 传 `nil`。

| 应用选择 | 依赖与行为 |
| --- | --- |
| Token、限流 | Token 依赖 Redis 服务和锁。普通限流可取 `auth.Limit`，强制要求实际限流时取 `auth.Enforced` |
| Event | Outbox 需要 `broker.Confirmed`，Kafka 无确认模式无法满足。单独启用 Inbox 时发布者可选 |
| HTTP 记录 | 内存模式要求 `records.Handler`。Kafka 和 Stream 在只发布时无需处理器，开启本地消费后需对应订阅能力 |
| 事务 | [tx.Require](component/common/db/tx/context.go) 要求相同根句柄绑定的实际事务。必须原子提交的写入使用它，普通查询可用 `tx.Exec` |

## 实例隔离

标准预设为每个应用创建独立的日志、时区、脱敏服务和响应编码器。并存的应用应使用不同的监听地址和日志目录。应用时区通过 `base.Location` 获取，框架不修改 `time.Local`。

- 在 `server.Wire` 返回值中设置 `server.Routing.Encoder`。独立 Gin 引擎可使用 `response.Middleware(enc)`。响应和访问记录均通过 `response.For(c)` 取得请求的编码器，默认使用 `response.DefaultEncoder{}`。
- 用 `logger.Info(ctx, ...)` 等带上下文的方法写日志。运行时按依赖顺序调用上游的 `plugin.ContextBinder`，标准 HTTP 请求和声明日志依赖的任务继承实例上下文。自定义任务需要实例日志时声明 `base.Log.Port()`。`WithoutCtx` 系列使用独立组件的进程默认日志。
- Gin 适配在 [ginlog](component/core/logger/ginlog) 和 [gintrace](component/core/traceid/gintrace) 中。Worker 可直接使用 `logger`、`traceid` 和按需选择的基础设施插件。

## 生命周期

1. `Run(ctx)` 按依赖顺序依次完成所有 `Init`、`Start`、`Check`。`Init` 失败的实例也会进入清理。`Start` 中同步验证监听端口，通过 `Tasks.Serve` 登记常驻服务，通过 `Tasks.Loop` 登记就绪后才会执行的循环。
2. 所有检查成功后统一放行。自建消费者可等候 `Tasks.Ready()`，同时监听 `Tasks.Active().Done()` 以响应启动失败。HTTP 在放行前返回 503。每次业务处理前调用 `Work.Admit()`，失败时停止领取，成功时在处理、提交或确认完成后调用返回的 `done`。需长期保留的任务不能绑定短期启动上下文。
3. 父上下文取消、`RequestStop` 或常驻任务异常退出都会关闭准入并取消 `Work.Intake`。逆序等待在途工作并执行 `Drain`，之后取消 `Work.Active`，逆序执行 `Stop`、等待任务退出，最后逆序 `Close`。HTTP 升级连接与自建子协程需由所属插件登记并等待退出。
4. 默认启动限时 30 秒，停机共 20 秒，`StopReserve` 和 `CloseReserve` 默认各预留总预算的四分之一。`Wait(ctx)` 可重复等待，取消等待不会打断清理。失败时用 `errors.Is/As` 读取 [错误分类和节点](boot/app/errors.go)，`r.Snapshot()` 可查阶段、任务数、在途数和占用链。观察回调走有界队列，繁忙时可能丢弃事件。
5. 超时后仍无法确认退出的实例及其传递依赖会保留，返回 `app.ErrBusy`。宿主应报告故障并退出。不能强制结束忽略取消的 Go 协程。

Kafka 和 Redis Stream 通过 `Sender` 提供发送能力，发布插件独占排空和关闭权限。异步入队成功只表示接受任务。`Drain` 拒绝新异步任务，等待已入队发送结束。`Close` 再关闭同步发布端。独立创建 Stream 组件时使用 `redisstream.NewComponents(ctx, cfg, client)`，调用方负责关闭组件和借出的 Redis 客户端。

Outbox 采用至少一次投递。发送确认后若回写重试依然失败，任务返回错误，保留本轮认领供超时恢复。补发时可能出现重复消息，消费者需要按事件 ID 去重。Inbox 将去重记录与业务写入放在同一事务中。

## 诊断与指标

`app.Options.Observer` 可接收阶段、状态、耗时和错误。`r.Snapshot()` 提供就绪状态、阶段历史、在途数、任务数、未退出的依赖链、观察事件丢弃数和组件统计。观察者不应永久阻塞。

通过 `metrics.WritePrometheus(w, r.Snapshot())` [导出单个应用的 Prometheus 文本](boot/metrics/prometheus.go)。接入方自行选择运维监听和访问控制。指标不包含消息 ID、原始错误或连接配置。

| 指标 | 统计口径 |
| --- | --- |
| `app_ready`、`app_inflight` | 是否允许新业务、各插件尚未释放的准入数 |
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
