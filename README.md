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
- 布尔字段只接受 `true`、`false` 和内容为这两个词的字符串，忽略字母大小写。可选布尔字段可以用 `null` 表示省略。空字符串、数字以及 `yes` 等写法会报错，错误中包含字段路径。`${COLLECT:true}` 仅在变量不存在时使用默认值，变量已设置为空时会报错。
- `Remove` 只移除定义。配置段没有使用者后可调用 `RemoveSection` 并删除对应 YAML。
- `plugin.Configured` 默认声明可以承接 `<段名>.enabled`。用 `ActivatedBy("kafka.publisher_enabled")` 改为其他角色，或用 `ActivatedBy()` 清空声明。插件的启用条件由 `Decide` 决定。角色声明用于校验配置要求，不自动开关实例。
- `plugin.Settings[T](key)` 要求显式打开的 `<段名>.enabled` 有活动插件承接。校验和布尔字段绑定遵循相同的规则，环境变量中的 `tRuE` 也表示开启。有默认开启、嵌套开关或能力要求时，用 `plugin.SettingsFor(key, roles)` 声明完整角色规则。两者都要求 `T` 实现 `Validate() error`。普通业务配置可用 `config.NewSection("orders", &Settings{}, validate)`。
- `Build(ctx)` 冻结清单，按配置决定启用项，检查缺失、冲突、类型和循环依赖，生成稳定顺序。此时不创建实例、不连接外部服务。`r.Plan()` 返回独立快照，列出单提供者、分组贡献者、条件约束、依赖类型、入口类型、跳过原因、降级实现和各阶段预算。`CloseOrder` 给出满足依赖关系的一种关闭顺序。修改配置后构建新的 Builder。
- `plugin.Fixed` 不复制配置。`plugin.Configured` 只接收单段副本。跨段选择可设置 `Definition.Sections`，例如 `[]string{"app", "http"}`。空切片不注入配置，`nil` 允许读取整份独立副本。`Config.Supplied` 检查根段或叶子是否出现，`Config.ExplicitlyEnabled` 只在对应布尔开关由用户显式打开时返回真。验证器与决策函数发生 panic 时返回 `app.ErrConfig`。

[能力契约](plugin/contract) 使用名称和 Go 类型共同标识。`Requires` 声明必需项，`Optional` 允许提供者缺席，有提供者时仍按依赖排序。`After` 只约束启动顺序，`CloseBefore` 只约束释放顺序。两者均不授予读取权限、不传递上下文、不保护资源。`Build` 分别检查启动图和关闭图中的环。使用其他插件的资源时必须声明能力依赖。`Constraint{IfPresent: a, Require: b}` 表示发布 `a` 的插件必须同时发布 `b`，`b` 要列入 `Requires` 或 `Optional`。每个 `Init` 只可读取已声明的能力，输出全部有效后才一起发布。不要将 `Scope` 保存到业务对象。简单的单输出资源可用 [plugin.Value](plugin/resource.go)，借用资源的 `closeFn` 传 `nil`。

### 声明插件角色和入口

从[三个可运行的插件模板](examples/plugins_test.go)开始。资源插件用 `plugin.Value` 创建计数器并在关闭时保存最终值，中间件用 `server.Middleware` 在请求结束后计数，Worker 用 `plugin.Job` 等待就绪和准入后发起一次本地请求。执行 `go test -count=1 -run TestPluginTemplates ./examples` 可验证关闭时计数为 1。按配置决定是否启动的 Worker 可以在 `plugin.Configured` 中返回 `plugin.JobSpec`。

以 [Stream 配置](plugin/builtin/redisstream/config.go) 的发布端为例，角色函数只返回当前需要的角色。启用发布开关后，至少一个承接该键的插件必须提供 `stream.Publish`。

```go
plugin.SettingsFor("redis_stream", func(c BootConfig) []plugin.Role {
    if !c.PublisherEnabled {
        return nil
    }
    return []plugin.Role{{
        Switch:   "publisher_enabled",
        Provides: []plugin.Port{stream.Publish.Port()},
    }}
})
```

同一角色的所有输出必须由同一个启用且未降级的插件提供。端口名、类型和分组属性必须匹配，即使当前没有消费者也会在 `Build` 时检查。替换、移除后重新添加和精简清单使用相同规则。

只借用依赖的 Worker 可使用 [plugin.Job](plugin/job.go)。绑定函数在 `Init` 中从 `Scope` 取出依赖，返回的启动函数在 `Start` 中登记任务。写法见[普通轮询](examples/worker/main.go)和[订阅任务](examples/stream-worker/main.go)。需要自行释放资源的插件应实现 `plugin.Unit`。标记 `Entry: plugin.Worker` 或 `Entry: plugin.Listener` 的实例必须实现 `Starter`，并在自己的 `Start` 内至少登记一个常驻任务。

`Build` 可单独用于检查装配计划。默认情况下，`Run` 在调用任何工厂和 `Init` 前先检查裁剪后的计划。没有业务 Worker 或 Listener 时直接返回 `app.ErrConfig`，资源状态保持 `NotAcquired`。通过预检后，每个入口还必须在 `Start` 中登记自己的任务。`pprof` 诊断监听、队列刷新、客户端维护等辅助任务由运行时管理，不能单独满足入口要求。纯资源宿主可显式使用 `app.Options{AllowNoEntry: true}`。这不会放宽已声明入口的任务登记要求。

`OnDemand` 用于无入口、无启用键的派生适配器。装配器从已选节点的输入、条件约束和入口条件出发，递归保留需要的适配器。无输出的入口可用 `RunIfAvailable` 声明运行条件。装配器先按名称查找已启用的提供者，逐项校验 Go 类型和分组属性，再决定是否跳过。

| 条件检查结果 | `Build` 行为 |
| --- | --- |
| 所有候选能力均缺席 | 裁剪该入口，然后校验启用的角色。成功跳过的原因见 `Plan.Skipped` 和 `Snapshot.Skipped` |
| 至少一项匹配，其余匹配或缺席 | 保留入口。读取能力仍须声明 `Requires` 或 `Optional` |
| 任一同名提供者的类型或分组不符 | 返回 `app.ErrConflict`，即使另一项已匹配也会报告冲突 |

`Build` 以裁剪后的清单校验角色。[plugin.SettingsFor](plugin/configured.go) 将绑定后的配置传给角色函数。`Switch` 对应插件声明的启用键。每个返回的角色都必须满足，关闭的角色不要加入返回列表。角色条件应与插件装配共用同一有效值。可选布尔字段用同一个默认值函数处理省略与 `null`，显式 `false` 优先。启用的角色默认必须有实际提供者，只有 `SkipIfMissing` 明确列出的候选能力全部缺席、且被裁剪入口的 `RunIfAvailable` 覆盖这些能力时才可跳过。被移除的插件、降级实现和无关的运行条件均不能满足角色。

例如，仅启用自动 Inbox 重投时没有传输可用，可以跳过调度器。Outbox 投递、Inbox 清理或强制重投要求最终清单保留调度入口，另一个可运行的 Worker 无法代替。见[调度器回归测试](boot/replay_test.go)。

### 内置能力的替换边界

| 插件 ID | 如何裁剪或替换 |
| --- | --- |
| `app`、`timezone` | 分别提供应用信息与时区。内置日志依赖两者，可单独替换 `timezone` |
| `redis`、`redis-service`、`redis-lock` | `redis` 创建并关闭连接池。服务和锁工厂独立借用客户端。更换锁实现时只需替换 `redis-lock` 并提供 `cache.Locks` |
| `redisstream-publisher`、`redisstream-consumer` | 分别由 `redis_stream.publisher_enabled` 和 `redis_stream.consumer_enabled` 启用。[纯订阅示例](examples/stream-worker/main.go) 直接选择 `ConsumerDefinition` |
| `httprecord`、`httprecord-consumer`、`http.record` | 分别负责提供记录服务、远端订阅与 Gin 采集，按各自 ID 替换。内存队列由记录服务统一排空并关闭 |
| `event-publisher`、`event-receiver`、`event-scheduler` | 按进程选择发件箱写入、事务收件与后台调度。单独写入时不需要锁或消息代理，须另有进程负责投递 |
| `db`、`tx` | 自带连接池时可分别替换两者，用 [dbplugin.LocalTx](plugin/builtin/db/tx_plugin.go) 从借入的根句柄构造执行器 |

| 应用选择 | 依赖与行为 |
| --- | --- |
| Token、限流 | `tokens.Service` 依赖 Redis 服务和锁。普通限流可取 `ratelimit.Limit`，强制要求实际限流时取 `ratelimit.Enforced` |
| Event 后台调度 | Outbox 投递需要 `events.Confirmed`，Kafka 无确认模式无法满足。`event.inbox_replay` 默认 `auto`，无传输实现时仅保存死信，提供了事件传输时要求支持确认。`required` 要求开启收件箱调度并提供确认能力，`off` 只关闭 Inbox 重投，Outbox 仍须确认 |
| HTTP 记录 | 生产与消费契约定义在 [accesslog](component/core/accesslog/record.go)。内存模式要求 `records.Handler`。Kafka 和 Stream 在只发布时无需处理器，开启本地消费后需对应订阅能力 |
| 事务 | [tx.Require](component/common/db/tx/context.go) 要求相同根句柄绑定的实际事务。必须原子提交的写入使用它，普通查询可用 `tx.Exec` |

### 按进程选择消息角色

以下开关默认关闭，可按需组合。使用同一个 Outbox 或 Inbox 的进程需要共享数据库与 `event.service_name`，未指定时使用 `app.name`。

| 开关 | 开启后的工作 |
| --- | --- |
| `event.publisher_enabled` | 提供 `events.Publisher`，在业务事务中写入发件箱 |
| `event.receiver_enabled` | 提供 `events.Receiver`，使用事务、锁和 Redis 处理去重与失败重试 |
| `event.outbox_dispatch_enabled` | 启动发件箱投递与死信处理，按 `outbox_cleanup_enabled` 决定是否清理 |
| `event.inbox_scheduler_enabled` | 按 `inbox_replay` 决定是否重投收件箱死信，按 `inbox_cleanup_enabled` 决定是否清理 |

例如，API 进程写入发件箱并消费 Stream，可使用以下配置片段。发件箱投递进程单独启用 `event.outbox_dispatch_enabled` 并配置支持确认的发布者。若收件箱开启调度且重投为 `off`，必须同时启用清理。`auto` 模式下，没有可用传输且没有其他投递或清理任务时会跳过整个调度器，死信保留在库中。只开启收件箱清理时，设置 `inbox_scheduler_enabled: true`、`inbox_cleanup_enabled: true` 和 `inbox_replay: off`。

```yaml
event:
  service_name: orders
  publisher_enabled: true
redis_stream:
  consumer_enabled: true
```

[事件契约](plugin/contract/events/keys.go) 使用 [wire.Delivery](component/common/event/wire/delivery.go) 传递实际主题、原始消息和稳定的投递位点。相同投递重试时沿用同一个 `Position`，重新投递产生新位点。Kafka 订阅传入 `kafkaadapter.Wrap(plugin.MustGet(scope, events.Receiver), handler)`。该[适配器](component/common/event/kafkaadapter/handler.go) 将分区和偏移量转换成位点，只有 `wire.Ack` 与 `wire.Drop` 允许提交。其他结果和异常按 `ConsumeRetryManaged` 重试，避免通用重试上限提前提交。

### 替换事件传输

发件箱投递、发件箱死信和收件箱重投只使用 [wire.Transport](component/common/event/wire/transport.go)。普通传输的 `Send(ctx, evt)` 按底层发送器的确认策略返回。可靠投递要求 `WaitsForAck()` 为真，`wire.SendConfirmed` 在实际发送前再次检查。内置事件调度插件可以独立编译，不依赖 Kafka 客户端。

精简清单需要 Kafka 投递时，登记 `kafkaplugin.PublisherDefinition()` 和 `kafkaplugin.EventTransportDefinition()`。[Kafka 适配器](component/common/event/kafkaadapter/transport.go) 借用 `broker.Publish` 将事件序列化为 JSON，使用 `EventID` 作为分区键。按需装配以整个插件为单位，适配器一旦入选，就须在 `Init` 兑现配置声明的全部输出。

| 请求的能力 | `kafka.required_acks` | 自定义发送器要求 |
| --- | --- | --- |
| 仅 `broker.Publish` | 任意合法值 | 实现 `kafka.Sender` 即可，事件适配器会被跳过，也可直接移除 |
| `events.Transport` | `0` | 允许普通发送。适配器只提供普通传输，无法独自满足 `events.Confirmed` 依赖 |
| `events.Transport` 或 `events.Confirmed` | 默认 `-1`、显式 `-1` 或 `1` | 同时发布两种能力。发送器须实现 `WaitsForAck() bool` 且返回真，否则 `Init` 返回 `wire.ErrAckRequired`，不会发送消息 |

自动重投会拒绝只声明普通传输的实现。普通 Kafka 与可靠事件使用不同通道时，先移除 `kafkaplugin.EventTransportName`，再通过 `plugin.Value(events.Confirmed, ...)` 注册支持同步确认的传输。普通 Kafka 发送与消费可继续工作，客户端仍由各自的资源插件关闭。参见[发送器替换测试](boot/event_transport_test.go)和[独立传输示例](boot/replay_test.go)。

独立调用 `Scheduler.Start` 时，调度器在全部轮询校验通过后统一启动。`Close` 和重启都会等待上一轮的轮询实际退出，随后再关闭发送池并汇总错误。轮询实现和锁调用必须响应取消。托管模式通过 `Prepare` 注册，退出等待由应用运行时负责。没有实际任务的 `Start` 或 `Prepare` 返回 `event.ErrNoTasks`。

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

### 替换中间件

HTTP 预设的 `cors.enabled` 和 `log.access.enabled` 默认开启。移除对应中间件时需要显式关闭开关或移除相应配置段。开关生效时，承接该角色的插件必须声明 `server.Layers.Port()` 并在 `Init` 贡献中间件。其他插件的贡献无法代替该角色。

只改实现时使用 `ReplaceImplementation`。下面的实现仅在原 CORS 插件启用时创建，关闭 `cors.enabled` 或移除配置段后都会跳过。

```go
layer := server.Middleware(100, nil, func(plugin.Scope) gin.HandlerFunc {
    return customCORS
})
if err := b.ReplaceImplementation("http.cors", layer.New); err != nil {
    return err
}
```

`ReplaceImplementation` 只使用传入的实例工厂，原定义继续决定配置、依赖、上下文、输出和入口类型。降级分支保留原工厂。新实例需要履行原契约。重复替换以最后一次为准。

需要更改依赖或启用条件时用 `Replace(id, definition)`，它在原位置整体替换同 ID 定义，清除之前的工厂替换。新定义自行声明配置角色和上下文。例如 `plugin.Fixed("http.cors", layer).ActivatedBy("cors.enabled")` 会在开关关闭时仍然安装该层。需要自定义选择逻辑时使用 `plugin.Configured` 或 `Definition.Decide`。

`boot.New` 已注册这些契约。手动装配时可用 `b.Section(builtin.DefaultConfigs(server.Layers)...)` 注册全部预设配置段，或用 `b.Section(corsplugin.ConfigSection(server.Layers), loggerplugin.HTTPConfigSection(server.Layers))` 只注册这两段。纯日志服务可使用 `loggerplugin.ConfigSection`，此时显式开启访问日志会得到配置错误。

移除 Token 时调用 `Remove("token")` 和 `RemoveSection("token")`，删除对应 YAML 后，关联中间件会跳过。单独移除 `cors` 段也会跳过 CORS。`log.access.enabled=false` 会跳过 `http.access`。仅设置 `http.port` 时可独立移除 `http.guard` 或 `http.listen`。

### 按进程装配 HTTP 记录

标准预设的 `http_record.middleware_enabled` 默认跟随 `http_record.enabled`。需要采集时，`http.record` 必须贡献 `server.Layers`，删除它或替换为空实现会在构建时报错。只需记录服务时显式关闭采集。完全移除时可以删除 `http_record` 配置段及对应 YAML，三个定义会一起跳过。

| 用途 | `http_record` 配置片段 | 需要另外提供的能力 |
| --- | --- | --- |
| HTTP 采集并在本进程处理 | `{enabled: true, provider: memory}` | `records.Handler`。内存消费者随服务启动，不能单独禁用或充当应用入口 |
| HTTP 采集并投递 Kafka | `{enabled: true, provider: kafka}` | `broker.Publish` |
| 仅向 Stream 发布 | `{enabled: true, middleware_enabled: false, provider: redis_stream}` | `stream.Publish` |
| 独立 Kafka 消费进程 | `{provider: kafka, consumer: {enabled: true, group_id: audit}}` | `broker.Consumers`、`base.App`、`records.Handler` |
| 独立 Stream 消费进程 | `{provider: redis_stream, consumer: {enabled: true, group_id: audit}}` | `stream.Consumers`、`base.App`、`records.Handler` |

发布和订阅可同时开启。`httprecord` 负责 `enabled`，`httprecord-consumer` 独立负责远端 `consumer.enabled`。替换发布者时，即使新实现也登记了 Worker，仍然需要相应的订阅实现。标准预设还需启用对应消息插件的 `publisher_enabled` 或 `consumer_enabled`。分进程时两端使用同一 `kafka_topic` 或 `stream`。首次创建 Stream 消费组默认读取已有记录，可设置 `consumer.stream_start: "$"` 只读新记录。

自定义后端通过 `httprecordplugin.Definitions(backend)` 注册，名称去除首尾空格并转为小写，`memory` 为内置名称。按需实现 `Backend.Publisher` 和 `Backend.Consumer`，签名均为 `func(httprecord.Config) (plugin.Spec, error)`。工厂在 `Build` 时校验当前启用的角色并返回计划，在 `Init` 时才连接外部资源。举例来说，仅发布时不会校验 Kafka 消费重试或 Stream 建组起点。禁用采集时忽略采集大小限制，配置文件仍检查未知字段与字段类型。见[自定义后端测试](plugin/builtin/httprecord/remote_test.go)。

精简进程通过 `b.Section(httprecordplugin.ConfigSection)` 登记配置，再用 `b.Use(httprecordplugin.Definitions(kafkarecord.Backend())...)` 选择 Kafka，使用 Stream 时改传 `streamrecord.Backend()`。只用内存队列时调用 `Definitions()` 即可。纯消费进程无需发布器、Gin 或另一种消息客户端，见[独立进程测试](plugin/builtin/httprecord/remote_test.go)。自建 HTTP 清单通过 `httprecordplugin.HTTPConfigSection(server.Layers)` 绑定采集角色。[Gin 采集层](component/common/httprecord/ginrecord/middleware.go) 通过回调读取身份信息，标准预设传入 `token.SessionIdentity`，匿名应用可传 `nil`。

## 实例隔离

标准预设为每个应用创建独立的日志、时区、脱敏服务和响应编码器。并存的应用应使用不同的监听地址和日志目录。应用时区通过 `base.Location` 获取，框架不修改 `time.Local`。

- 在 `server.Wire` 返回值中设置 `server.Routing.Encoder`。独立 Gin 引擎可使用 `response.Middleware(enc)`。响应和访问记录均通过 `response.For(c)` 取得请求的编码器，默认使用 `response.DefaultEncoder{}`。
- 用 `logger.Info(ctx, ...)` 等带上下文的方法写日志。绑定器通过 `plugin.Key[plugin.ContextBinder]` 发布。`Definition.Context` 声明可选绑定。`ReplaceImplementation` 保留原绑定，整体 `Replace` 使用新定义的绑定。运行时沿资源依赖传递绑定，同一能力只绑定一次。标准 HTTP 请求和声明日志依赖的任务继承实例上下文。自定义任务需要实例日志时声明 `base.Log.Port()`。`WithoutCtx` 系列使用独立组件的进程默认日志。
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

1. `Run(ctx)` 按依赖顺序依次完成所有 `Init`、`Start`、`Check`。显式声明健康策略的节点在工厂返回后、进入 `Init` 前校验 `HealthChecker`，契约缺失的实例不获取资源。已进入 `Init` 的实例即使初始化失败也会进入清理。`Start` 中同步验证监听端口，通过 `Tasks.Serve` 登记常驻服务，通过 `Tasks.Loop` 登记就绪后才会执行的循环。
2. 启动检查通过且首次健康探测符合策略后统一放行。Kafka 与 Redis Stream 在 `Start` 中向共享管理器预留订阅 ID，重名会中止启动并回收预留项。自建消费者可在 `Tasks.Serve` 中用 `task.WaitReady(w.Intake, tasks.Ready())` 等待放行，启动回滚时也须释放已预留资源。HTTP 在放行前返回 503。HTTP 使用 `Work.Admit()` 立即判断准入。消费者在拉取前调用 `Work.WaitForIntake()`，已取到的消息通过 `Work.AwaitAdmission()` 等待恢复，停机时退出等待并保留未确认消息。准入成功后在处理、提交或确认完成时调用返回的 `done`。需长期保留的任务不能绑定短期启动上下文。
3. 父上下文取消、`RequestStop` 或常驻任务异常退出都会关闭准入并取消 `Work.Intake`。等待在途工作并执行 `Drain`，之后取消 `Work.Active`，执行 `Stop`、等待任务退出，最后执行 `Close`。`Init` 成功且资源未受保护的插件只要实现了 `Stop` 就会调用，包括没有 `Start` 或启动中途回滚的插件。`Init` 部分失败的插件直接清理。每一阶段先处理下游，再处理上游，无关分支并行清理。HTTP 升级连接与自建子协程需由所属插件登记并等待退出。
4. 默认启动限时 30 秒，停机共 20 秒，`StopReserve` 和 `CloseReserve` 默认各预留总预算的四分之一。`Wait(ctx)` 可重复等待，取消等待不会打断清理。失败时用 `errors.Is/As` 读取 [错误分类和节点](boot/app/errors.go)，`r.Snapshot()` 可查阶段、任务数、在途数和占用链。观察回调走有界队列，繁忙时可能丢弃事件。
5. 进入停机后，只有所有分支都为 `context.Canceled` 的任务退出错误会被忽略。与取消合并的提交失败仍会使 `Run` 返回错误。确认已退出但冲刷失败时，`Stop` 和 `Close` 应返回普通错误，清理会继续。
6. `Stop` 或 `Close` 主动报告 `plugin.ErrBusy`、发生 panic 或未在宿主期限内完成时，运行时保留该节点及其资源依赖，`Run` 返回 `app.ErrBusy`。已返回的内部请求超时作为普通错误上报。`Init`、`Start`、`Check`、健康探针和常驻任务报告的占用一直保留，包括宿主超时后才收到的占用。常驻任务或探针报告占用时，运行时会先保护资源依赖链，再发出停机信号。只有 `Drain` 单独返回的占用，才允许由显式 `Stop` 成功且所有任务和在途工作退出后解除。保护状态会跳过可能破坏资源的实例钩子，运行时仍在停止预算内等待已登记任务和在途业务退出，将收尾错误合并进 `Run` 和 `Wait` 的返回值。宿主应记录未释放资源并退出。Go 无法强制回收忽略取消的协程。

托管轮询在等待锁和重试时使用 `Work.Intake`。取得执行锁后才申请准入。停机时若准入失败则归还两把锁。已准入的任务使用 `Work.Active`，解锁后释放在途计数。

托管 Stream 的实际阻塞读取时长取配置、距离下一次认领的时间和 `Plan.Budget.MaxIntakeBlock` 的最小值。宿主上限为停机总时长扣除 `CloseReserve` 后的三分之一，低于 100 毫秒时使用非阻塞读取和可取消的短等待。框架 Redis 客户端还为读消息、认领和查询投递次数分别设置 `2 × MaxIntakeBlock` 的请求时限。托管 `Subscribe` 要求外借的 go-redis 客户端启用 `ContextTimeoutEnabled: true`。内置客户端已开启。未开启时订阅会在创建消费组前失败。所有读取直接经过原客户端，保留命令钩子。取消读取不能撤销 Redis 已执行的命令，未确认消息仍由消费组从 PEL 认领。消费插件显式配置的 `block_ms` 达到或超过停机时长减去 `CloseReserve` 时，`Build` 会拒绝该配置。

健康暂停期间，Kafka 保留已领取的消息，暂停重试计数和下一次业务尝试，成功处理的消息仍可提交。Stream 先确认本批已成功的部分，释放对应在途计数。恢复后仅处理仍属于原消费者且投递代次未变的消息。`Work.PauseCount` 还能检测一次处理过程中已经完成的暂停与恢复。消息从校验归属到业务提交之间仍可能被其他实例接管，处理器必须保证幂等。

Kafka 和 Redis Stream 通过 `Sender` 提供发送能力，发布插件独占排空和关闭权限。异步入队成功只表示接受任务。`Drain(ctx)` 拒绝新异步任务，等待已入队发送结束。发布队列与 Outbox 发送池使用应用传入的排空截止时间。到期时取消任务并上报超时，等待实际退出后才允许释放依赖。`Close` 再关闭同步发布端。独立创建 Stream 组件时使用 `redisstream.NewComponents(ctx, cfg, client)`，调用方负责关闭组件和借出的 Redis 客户端。

Outbox 采用至少一次投递。发送确认后若回写重试依然失败，任务返回错误，保留本轮认领供超时恢复。补发时可能出现重复消息，消费者需要按事件 ID 去重。Inbox 将去重记录与业务写入放在同一事务中。

## 诊断与指标

通过 `r.Plan().Steps` 可以追溯插件的选择过程。计划只含标识和能力名等装配信息，不包含配置值或工厂。

| 字段 | 解释 |
|---|---|
| `ActivationKeys`、`ActivatedBy` | 声明可承接的配置角色、本次实际满足的角色。插件可独立启用，后者允许为空 |
| `RunIfAvailable`、`MatchedBy` | 条件入口的候选能力、本次实际可用的所有候选能力。用 `Providers` 或 `Contributors` 查询提供者。条件本身不增加资源依赖 |
| `OnDemand`、`RequestedBy` | 是否为按需适配器、直接请求该适配器的插件 ID。对多层适配器可逐层追溯 |

`app.Options.Observer` 可接收阶段、状态、耗时和错误。观察者不应永久阻塞。`r.Snapshot()` 提供就绪状态、阶段历史、在途数、任务数、观察事件丢弃数和组件统计。`TaskDetails` 记录每个任务的名称、状态、起止时间和失败原因。通过 `errors.AsType[*app.PanicError](err)` 可读取 panic 栈。

`History` 记录钩子的开始时间、耗时、结果和错误分类。钩子执行中被中断时保留原阶段的 `interrupted` 记录。钩子随后返回时追加 `<阶段>.late`，结果为 `returned_late`，耗时从原钩子开始计算。例如 `drain.late` 只返回占用，且后续 `Stop` 成功、任务和在途业务均已退出时，`Recovered` 标记在这条占用记录上，原始超时仍然保留。应用结束后才返回的结果只补充快照历史，不再发送观察事件，也不会改变退出结果或解除资源保护。

`Resources` 区分已释放、释放失败、仍受保护等状态。`Blockers` 记录阻塞源、阶段、原因和资源路径。停机时，探针、未返回的钩子、任务和在途业务共用停止截止点。某项超时后，运行时继续检查其余项，分别记录未完成的条件。`Busy` 按受保护的插件计数。`Shutdown` 记录总耗时、剩余预算和各阶段起止时间、截止点与剩余预算。

### 健康检查和业务准入

默认不开启探测。`HealthInterval` 为零时，只有显式指定策略的节点参与启动探测。`Degradable` 首次失败后，每秒复查一次，首次恢复即停止复查。其余情况只探测一次。设置正间隔后，所有实现 `plugin.HealthChecker` 的节点都在放行前并行探测，随后按间隔复查。内置 DB 与 Redis 客户端支持探测。策略按启用的插件 ID 设置。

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

| 策略 | 首次探测失败 | 运行中探测失败 |
| --- | --- | --- |
| `Critical` | 中止启动并回滚 | 取消就绪。`PauseOnCriticalFailure` 为真时暂停接收新业务，所有关键节点恢复后重新放行 |
| `Degradable`，周期探测默认值 | 允许启动，暂不就绪 | 标记降级，继续接收业务 |
| `Informational` | 仅记录结果 | 仅记录结果 |

`Snapshot.Ready` 表示就绪，`Admitting` 表示当前接受新业务。暂停期间 HTTP 返回 503，托管消费者和轮询任务等待恢复，已开始的工作继续执行。`Snapshot.Health` 记录检查时间、最近状态变化和上次成功时间。每个节点最多运行一个探针，超时后等待其实际退出再开始下一次探测。停机截止时仍未退出的探针会保护资源。任何策略下的 `plugin.ErrBusy` 都触发保护和停机。

探针返回 `plugin.ErrBusy` 时，同步记录不健康状态和资源保护原因。即使超时后才返回占用，或同时返回 `context.DeadlineExceeded`，资源保护原因和健康码仍为 `RESOURCE_BUSY`。可对 `HealthStatus.Err` 使用 `errors.Is` 检查组合错误。探针未在停机的 `stop.health` 截止前退出时，快照保留上次成功时间，`plugin_healthy` 降为 0。迟到的成功结果只能结束运行标记，不能解除资源保护。

### Prometheus 指标

通过 `metrics.WritePrometheus(w, r.Snapshot())` [导出单个应用的 Prometheus 文本](boot/metrics/prometheus.go)。接入方自行选择运维监听和访问控制。指标不包含消息 ID、原始错误或连接配置。

| 指标 | 统计口径 |
| --- | --- |
| `app_ready`、`app_degraded`、`app_admitting`、`plugin_healthy` | 应用是否就绪、降级、接收业务和各节点最近探测结果 |
| `plugin_probe_running`、`plugin_probe_unfinished` | 当前是否有未返回的探针、是否曾超过停机等待时限。后者在本次运行中保持 |
| `plugin_probe_timeouts_total` | 按探测轮次累计超时。同一轮等待超时、停机超时和迟到的超时错误只计一次 |
| `plugin_health_changed_timestamp_seconds`、`plugin_last_healthy_timestamp_seconds` | 最近健康状态变化与上次成功时间，尚无记录时省略 |
| `plugin_resource_state` | 各节点当前资源状态 |
| `shutdown_duration_seconds`、`shutdown_remaining_seconds` | 停机总耗时和剩余预算 |
| `shutdown_stage_duration_seconds`、`shutdown_stage_remaining_seconds` | 各停机阶段耗时和剩余预算 |
| `app_inflight`、`app_tasks` | 每个插件尚未释放的准入数、尚未退出的任务数 |
| `plugin_phase_duration_seconds`、`plugin_phase_failures_total`、`plugin_phase_recovered_total` | 每个插件阶段的耗时、失败次数和已解除占用次数。阶段包含契约校验，入口未登记任务时 `start` 失败计 1 次，与快照历史和观察事件一致 |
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
