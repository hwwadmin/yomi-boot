# 后台任务

[返回使用指南](guide.md)

后台任务可以单独运行。比如每秒同步一次订单，或从 Redis Stream 读取订单消息，都可以直接从 `app.New` 开始，无需启动 HTTP 服务。

## 每隔一段时间执行一次

打开[定时任务示例](../examples/worker/main.go)，按下面三步换成自己的任务。

1. 把 `process(ctx)` 换成实际的业务操作，数据库查询等耗时操作沿用传入的 `ctx`。
2. 修改 `time.NewTicker(time.Second)` 设置执行间隔。示例每次处理完才开始下一轮，不会并发执行同一个任务。
3. 在 `r.Manage("worker", app.Hooks{Entry: true, Start: start})` 中指定任务名称。需要数据库时，先[托管连接池](composition.md)，用 `worker := newWorker(db)` 构造任务，再将 `Start` 设为 `worker.Start`。

要验证原始示例，在仓库根目录执行 `go run ./examples/worker`。每秒会看到一条 `tick`，按 Ctrl+C 可以停止。

## 服务停机时，怎样把手头的任务做完？

自行编写循环时，看[任务示例](../examples/worker/main.go)中的两个上下文。

- `w.Intake` 控制是否继续领新任务。等锁、重试或等下一轮时要响应它的取消。拉取时传入 `w.Intake`，取消后退出循环。
- `w.Active` 传给已经开始的业务。拿到消息后先调用 `done, ok := w.Admit()`。如果 `ok` 为假，退出并保留未确认的消息。否则在处理和确认结束后调用 `done()`。每轮及时释放，避免在长循环里堆积 `defer`。

停机时，已准入的工作可以继续处理和确认，直到排空阶段结束。尚未准入的消息不提交 Kafka 位点，也不向 Redis Stream 发送确认，留待后续处理。
