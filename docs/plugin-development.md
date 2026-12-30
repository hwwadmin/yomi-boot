# 编写插件

[返回使用指南](guide.md)

假设要统计 HTTP 请求次数。让一个插件创建计数器，另一个中间件负责计数。这样每个应用都有自己的计数器，测试时也可以单独替换它。

## 1. 定义并提供计数器

把下面的定义放在业务包里。资源键用 `github.com/hwwadmin/yomi-boot/capability` 定义，插件取值和注册仍使用 `github.com/hwwadmin/yomi-boot/plugin`。`requests` 是两个插件共用的键，约定了名称和 Go 类型。`counter` 是创建计数器的插件 ID。

```go
var requests = capability.Define[*atomic.Int64]("orders.requests")

func counter() plugin.Definition {
    return plugin.Fixed("counter", plugin.Value(requests, nil,
        func(context.Context, plugin.Scope) (*atomic.Int64, error) {
            return new(atomic.Int64), nil
        }, nil))
}
```

`plugin.Value` 的第二个参数列出需要的依赖，最后一个参数负责释放资源。计数器没有依赖，也无需关闭，所以这两处都填 `nil`。如果插件自己打开了连接，就提供关闭函数。借用别人的连接时，由创建连接的插件负责关闭。

## 2. 在中间件里使用它

先用 `requests.Port()` 声明需要计数器，再用 `plugin.MustGet` 取出它。只在初始化时读取 `Scope`，请求处理函数里直接使用 `n`。

```go
func countRequests() plugin.Definition {
    layer := web.Middleware(250, []capability.Port{requests.Port()}, func(s plugin.Scope) func(http.Handler) http.Handler {
        n := plugin.MustGet(s, requests)
        return func(next http.Handler) http.Handler {
            return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
                next.ServeHTTP(w, r)
                n.Add(1)
            })
        }
    })
    return plugin.Fixed("http.count", layer)
}
```

在[标准 HTTP 项目](http.md#在响应头里添加服务名)中调用 `b.Use(counter(), countRequests())` 并检查返回的错误。框架会先创建计数器，再把它交给中间件。若还要在停机时保存计数，见[完整示例和测试](../examples/plugins_test.go)。

## 3. 按需声明依赖

| 需求 | 写法 |
| --- | --- |
| 缺了就无法工作 | 写进 `Requires`。缺少提供者时，`Build` 会报错 |
| 有就用，没有也能工作 | 写进 `Optional`，用 `plugin.Find` 判断是否存在。提供者存在但初始化失败时，应用仍会回滚 |
| 给已有定义添加可选依赖 | 用 `def.WithOptional(key.Port())` 返回新定义。重复的键会去重，已有必需依赖仍然必需 |
| 多个插件都能提供，比如一组中间件 | 用 `DefineGroup` 定义，`Contribute` 加入，`Collect` 按初始化顺序读取。普通 `Define` 只允许一个提供者 |

后台任务可以用 [plugin.Job](workers.md)。例如 `job = job.WithOptional(base.Log.Port())` 会在应用提供日志时绑定上下文。必须使用该日志实例时，把 `base.Log.Port()` 放进 `Requires`。两种方式都使用 `logger.Info(ctx, ...)` 等带上下文的方法。框架沿资源依赖传递 `ContextBinder`，同一个键只绑定一次。

需要自己管理初始化和释放时实现 [plugin.Unit](../plugin/plugin.go)。把打开连接等动作放在 `Init`，以便启动失败时清理。

## 什么时候需要配置开关？

始终启用的插件可以用 `plugin.Fixed`。需要按 YAML 决定是否启用时，用 `plugin.Configured` 读取对应配置段，关闭时返回 `plugin.Disabled("原因")`。业务自己的配置段可用 `config.NewSection` 注册。

例如数据库连接池和事务插件都读取 `db` 配置，只有连接池负责 `db.enabled`。两个构建函数都按配置决定是否启用。

```go
pool := plugin.Configured("db", "db", buildPool).ActivatedBy("db.enabled")
tx := plugin.Configured("tx", "db", buildTx)
```

`Configured` 和 `ConfiguredIfPresent` 都只读取配置。`ActivatedBy` 声明开关归属，实际启用条件仍由插件回调决定。配合 `plugin.Settings` 注册配置段后，如果显式开启 `db.enabled` 却移除连接池，保留事务插件也无法通过 `Build`。

有多个开关、默认开启或指定输出时，用 `plugin.SettingsFor` 返回当前需要的 `Role`。同一个角色要求的输出和入口必须由同一个正常启用的插件提供。

需要读取多个配置段时，用 `Definition.Sections` 列出段名。`nil` 会传入完整副本，空切片不传任何段。`Config.Supplied` 检查用户有没有填某项，`ExplicitlyEnabled` 检查是否明确填了真值。具体接口见[配置定义](../plugin/configured.go)。

## 直接编写 Spec

`plugin.Value` 和 `plugin.JobSpec` 会设置正常启用模式。手写 `plugin.Spec` 时选一个 `Mode`。

| 模式 | 用途 |
| --- | --- |
| `plugin.ModeEnabled` | 正常启用，允许承接配置开关 |
| `plugin.ModeDisabled` | 零值，跳过实例创建。推荐用 `plugin.Disabled("原因")` |
| `plugin.ModeFallback` | 关闭功能时提供降级实现。不能满足已开启的角色，`ReplaceImplementation` 也会保留这个实现 |
| `plugin.ModeOnDemand` | 只有被选中的消费者需要时才装配。必须有输出，不能是入口或承接开关 |

一般只需声明资源依赖。特殊约束集中在 `Spec.Advanced`，类型为 `plugin.AdvancedOptions`。

- 无输出入口可用 `RunIfAvailable` 指定候选能力，全部缺席才跳过。已开启的角色还要用 `Role.SkipIfMissing` 明确允许跳过。名称相同但类型或分组不匹配会报错。
- `Constraints` 中的 `plugin.Constraint{IfPresent: a, Require: b}` 要求提供 `a` 的插件同时提供 `b`。仍须把 `b` 放入 `Requires` 或 `Optional`。
- `After` 仅约束启动顺序，`CloseBefore` 仅约束释放顺序。两者都不授予资源访问权限，也不传递上下文或占用状态。
- `IntakeBlock` 声明显式设置的单次阻塞领取时长。涉及阻塞领取的组件还应遵守 [Worker 的停机预算](workers.md)。
