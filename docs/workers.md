# 后台任务和消息消费

[返回使用指南](guide.md)

后台任务可以单独运行。比如每秒同步一次订单，或从 Redis Stream 读取订单消息，都可以直接从 `app.New` 开始，无需启动 HTTP 服务。

## 每隔一段时间执行一次

打开[定时任务示例](../examples/worker/main.go)，按下面三步换成自己的任务。

1. 把 `process(ctx)` 换成实际的业务操作，数据库查询等耗时操作沿用传入的 `ctx`。
2. 修改 `time.NewTicker(time.Second)` 设置执行间隔。示例每次处理完才开始下一轮，不会并发执行同一个任务。
3. 在 `plugin.Job` 中给任务起一个唯一的插件 ID。如果任务要用数据库等资源，在第二个参数声明依赖，初始化时从 `Scope` 取出。

要验证原始示例，在仓库根目录执行 `go run ./examples/worker`。每秒会看到一条 `tick`，按 Ctrl+C 可以停止。

## 只接收消息，需要打开哪些开关？

| 消息服务 | 只接收 | 只发送 |
| --- | --- | --- |
| Redis Stream | `redis_stream.consumer_enabled` | `redis_stream.publisher_enabled` |
| Kafka | `kafka.consumer_enabled` | `kafka.publisher_enabled` |

把需要的开关设成 `true`，并配置对应的连接。接收和发送可以同时开启。开启订阅后，还要注册具体的处理函数。单独开启客户端不会自动处理订单。

以 [Stream 消费者](../examples/stream-worker/main.go)为例，`orders` 任务只需要 Redis 客户端和订阅插件。把 `GroupConfig` 中的流名和组名改成自己的，给同组的每个实例设置不同的 `Consumer`。业务成功后再返回 `redisstream.HandleAck`。

### 用测试消息确认接入

请选择专用的 Redis 测试库。示例会消费并确认 `demo:orders` 中已有的消息。[示例配置](../examples/stream-worker/config.yml)默认连接 `127.0.0.1:6379` 的 0 号库，可通过 `YOMI_REDIS_ADDR` 和 `YOMI_REDIS_DB` 修改。

在仓库根目录执行 `go run ./examples/stream-worker`。再用连接到同一个库的 Redis 客户端执行下面两条命令，看到消费者打印消息 ID 后再执行第二条。

```text
XADD demo:orders * payload hello
XPENDING demo:orders order-workers
```

如果测试流里只有这条消息，确认后待处理数量应为 0。消息正文仍留在流里。业务要能处理重复投递，详见[消息保留与可靠投递](operations.md#消息保留与可靠投递)。

## 服务停机时，怎样把手头的任务做完？

使用内置订阅时，框架负责暂停拉取和等待确认。自行编写循环时，看[任务示例](../examples/worker/main.go)中的两个上下文。

- `w.Intake` 控制是否继续领新任务。等锁、重试或等下一轮时要响应它的取消。拉取前调用 `w.WaitForIntake()`，服务暂停时会等待恢复。
- `w.Active` 传给已经开始的业务。拿到消息后先调用 `done, ok := w.AwaitAdmission()`。如果 `ok` 为假，退出并保留未确认的消息。否则在处理和确认结束后调用 `done()`。每轮及时释放，避免在长循环里堆积 `defer`。

暂停期间，Kafka 保留已领的消息，已成功的仍可提交。Stream 先确认本批已完成的部分，恢复后会重新检查剩余消息是否还属于当前消费者。

## Redis 读取超时怎么设？

自带的 Redis 客户端已经启用 `ContextTimeoutEnabled`。如果借用项目自己的 go-redis 客户端，托管订阅要求设置 `ContextTimeoutEnabled: true`。

显式设置的 `redis_stream.block_ms` 要短于 `ShutdownTimeout - CloseReserve`。例如默认停机时限为 20 秒，关闭连接预留 5 秒，`block_ms` 要小于 15000。框架还会按下一次认领时间和 `r.Plan().Budget.MaxIntakeBlock` 缩短等待。具体计算见[读取逻辑](../component/common/redisstream/consumer.go)。
