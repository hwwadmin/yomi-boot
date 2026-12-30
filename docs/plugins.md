# 增删和替换插件

[返回使用指南](guide.md)

插件把一项功能交给框架管理。比如 `redis` 负责连接 Redis，`redis-lock` 借用这条连接提供分布式锁。想换一套锁的实现，只换 `redis-lock` 就够了。

## 从哪里开始？

- 想**自己选组件**，从 `b := app.New(app.Options{})` 开始。调用 `b.Section(...)` 注册配置，再用 `b.Use(...)` 添加插件。只订阅消息可以参考 [Stream 消费者](../examples/stream-worker/main.go)。
- 想**使用标准 HTTP 服务**，从 `b, err := boot.New(app.Options{})` 开始，先检查错误。它已包含[常用插件](../plugin/builtin/plugins.go)和 [HTTP 中间件](../boot/middleware.go)。加入业务路由后调用 `boot.Serve(b)`。无需增删预设时也可以直接用 `boot.Run(defs...)`。

下面的操作都要在 `b.Build(ctx)` 或 `boot.Serve(b)` 之前完成。每次构建都要用新的 `b`。

| 要做的事 | 调用 | 要留意的地方 |
| --- | --- | --- |
| 加一个插件 | `b.Use(def)` | 插件 ID 不能重复 |
| 只换实现 | `b.ReplaceImplementation(id, factory)` | 保留原来的开关、依赖和输出，停用时的备用实现也保留 |
| 连依赖或开关一起改 | `b.Replace(id, def)` | 新定义必须同名，自己声明开关、依赖和输出。之前单独换过的实现会被覆盖 |
| 删掉插件 | `b.Remove(id)` | 检查是否还有其他插件需要它 |
| 删掉配置段 | `b.RemoveSection(key)` | 没有其他插件使用这段配置时再删，并同步清理 YAML |

## 项目已经有身份校验，如何移除内置 Token 服务？

在 `boot.New` 之后移除内置 Token 服务和配置段。每一步都可能返回错误。

```go
if err := b.Remove("token"); err != nil {
    return err
}
if err := b.RemoveSection("token"); err != nil {
    return err
}
```

再删掉 YAML 中的 `token` 段。标准 HTTP 服务会跳过 `http.token`。如果还需要 Token 服务，只想改某个中间件，见 [HTTP 和中间件](http.md)。

## 常见功能对应哪个插件？

| 想改的功能 | 从这里找 |
| --- | --- |
| ID 生成 | [HTTP 示例](../examples/standard/main.go)用 `Replace` 把 `snowflake` 换成本地计数器。计数器仅用于单进程演示 |
| 数据库和事务 | `db` 提供连接，`tx` 提供事务。复用项目已有的连接时，参考 [dbplugin.LocalTx](../plugin/builtin/db/tx_plugin.go) |
| Redis 和限流 | `redis` 管连接，`redis-service` 提供常用操作，`redis-lock` 管锁。业务必须实际限流时依赖 `ratelimit.Enforced`，允许关闭时用 `ratelimit.Limit` |
| 日志和时区 | `logger` 使用 `app` 和 `timezone`。只替换日志输出可参考[自定义输出示例](../boot/extensions_test.go) |
| 消息和事件 | [发送和订阅](workers.md)可以分开启用。[写发件箱、接收事件和后台投递](events.md)也可以分开部署 |

## 改完怎样检查？

调用 `b.Build(ctx)` 就能检查配置和依赖，内置插件此时还不会连接数据库或消息服务。构建成功后，`r.Plan().Steps` 列出选中的插件，`r.Plan().Skipped` 说明其他插件为什么被跳过。

如果提示缺少依赖，先看报错里哪个插件需要这项功能。替换实现时要继续提供它需要的[接口](../plugin/contract)。要定义新接口，见[编写插件](plugin-development.md)。
