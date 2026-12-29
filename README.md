# yomi-boot

Go 应用启动与基础设施库。业务代码通过构造函数接收依赖，应用在启动前选择插件和配置，在一个运行时内统一管理 HTTP、消息、轮询与资源释放。

## 从示例开始

在仓库根目录执行下列任一命令。三个示例均可用 Ctrl+C 停止。

| 入口 | 运行命令 | 可观察行为 |
| --- | --- | --- |
| [纯 Worker](examples/worker/main.go) | `go run ./examples/worker` | 每秒处理一次任务，无需 HTTP 或 YAML |
| [标准库 HTTP](examples/minimal-http/main.go) | `go run ./examples/minimal-http` | `GET http://127.0.0.1:8080/health` 返回 204 |
| [标准 Gin 预设](examples/standard/main.go) | `go run ./examples/standard` | `GET http://127.0.0.1:8081/id` 返回本地自增 ID，演示替换雪花 ID 及移除原配置段 |

标准示例中的计数器只适用于单进程演示。实际使用雪花 ID 时请保留内置提供者并为每个实例指定唯一的 `snowflake.worker_id`。

## 选择和替换插件

- 精简应用从 [app.New](boot/app/builder.go) 开始。用 `Section` 登记配置段工厂，`Use` 添加定义，`Replace` 按相同 ID 替换，`Remove` 移除。不要引入不需要的插件包。
- [boot.New](boot/boot.go) 预装 [17 个基础设施定义](plugin/builtin/plugins.go)、配置段、Gin 引擎和 HTTP 监听。业务用 `server.Wire` 声明依赖，返回路由、中间件和匿名路径，再调用 `boot.Serve(b)`。无需定制清单时可用 `boot.Run(defs...)`。
- `app.Options.ConfigPath` 指定配置文件。注册了配置段且未指定路径时读取 `config/<YOMI_CONFIG>.yml`，环境名默认 `dev`。精简应用没有配置段和路径时不读文件。未知根段和结构体内的未知字段均报错。环境变量按标量展开，字符串列表可以用 YAML 数组，或使用逗号分隔的环境变量值。
- 插件和配置分开管理。Kafka 发布、消费共用一段配置。移除某个插件会保留配置段，完全不用该配置时再调用 `RemoveSection` 并删除对应 YAML。内置 DB 与事务均受 `db.enabled` 控制。自带连接池时可分别替换 `db` 和 `tx`，用 [dbplugin.LocalTx](plugin/builtin/db/tx_plugin.go) 从借入的根句柄构造执行器。
- `Build(ctx)` 冻结清单，按配置决定启用项，检查缺失、冲突、类型和循环依赖，生成稳定顺序。此时不创建实例、不连接外部服务。`r.Plan()` 可查依赖、能力、跳过项和原因。修改配置后构建新的 Builder。

[能力契约](plugin/contract) 使用名称和 Go 类型共同标识。`Requires` 声明必需项，`Optional` 允许提供者缺席，有提供者时仍按依赖排序。`After` 只约束顺序，不授予读取权限。每个 `Init` 只可读取已声明的能力，输出全部有效后才一起发布。不要将 `Scope` 保存到业务对象。简单的单输出资源可用 [plugin.Value](plugin/resource.go)，借用资源的 `closeFn` 传 `nil`。

| 应用选择 | 依赖与行为 |
| --- | --- |
| Token、限流 | Token 依赖 Redis 服务和锁。普通限流可取 `auth.Limit`，强制要求实际限流时取 `auth.Enforced` |
| Event | Outbox 需要 `broker.Confirmed`，Kafka 无确认模式无法满足。单独启用 Inbox 时发布者可选 |
| HTTP 记录 | 内存模式要求 `records.Handler`。Kafka 和 Stream 在只发布时无需处理器，开启本地消费后需对应订阅能力 |
| 事务 | [tx.Require](component/common/db/tx/context.go) 要求相同根句柄绑定的实际事务。必须原子提交的写入使用它，普通查询可用 `tx.Exec` |

## 生命周期

1. `Run(ctx)` 按依赖顺序依次完成所有 `Init`、`Start`、`Check`。`Init` 失败的实例也会进入清理。`Start` 中同步验证监听端口，通过 `Tasks.Serve` 登记常驻服务，通过 `Tasks.Loop` 登记就绪后才会执行的循环。
2. 所有检查成功后统一放行。HTTP 在放行前返回 503。每次业务处理前调用 `Work.Admit()`，失败时停止领取，成功时在处理、提交或确认完成后调用返回的 `done`。需长期保留的任务不能绑定短期启动上下文。
3. 父上下文取消、`RequestStop` 或常驻任务异常退出都会关闭准入并取消 `Work.Intake`。逆序等待在途工作并执行 `Drain`，之后取消 `Work.Active`，逆序执行 `Stop`、等待任务退出，最后逆序 `Close`。HTTP 升级连接与自建子协程需由所属插件登记并等待退出。
4. 默认启动限时 30 秒，停机共 20 秒，`StopReserve` 和 `CloseReserve` 默认各预留总预算的四分之一。`Wait(ctx)` 可重复等待，取消等待不会打断清理。失败时用 `errors.Is/As` 读取 [错误分类和节点](boot/app/errors.go)，`r.Snapshot()` 可查阶段、任务数、在途数和占用链。观察回调走有界队列，繁忙时可能丢弃事件。
5. 超时后仍无法确认退出的实例及其传递依赖会保留，返回 `app.ErrBusy`。宿主应报告故障并退出。标准预设使用进程级时区、日志和响应编码器，按单实例使用。自定义响应编码器应在启动前调用一次 `response.MustRegister`。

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
