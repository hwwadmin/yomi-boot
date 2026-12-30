# 启动和停机故障排查

[返回使用指南](guide.md)

先区分错误出现的时间。编译时报参数缺失或接口不匹配，检查[应用入口](composition.md)的构造调用。`config.Load` 报错时检查配置字段和环境变量。

## 启动失败，先查什么？

- 看 `Run` 返回的错误。用 `errors.As` 读取 [app.LifecycleError](../app/errors.go) 的资源名、阶段和原因。`app.ErrConfig` 表示配置问题，`app.ErrContract` 表示违反生命周期约定。
- 看 `r.Snapshot().Resources` 确认资源是否已托管。找不到目标时，检查启动函数中的条件分支和构造错误。
- 如果错误包含 `app.ErrTaskExited`，看资源名和任务名。常驻任务在停机前返回，即使没有报错，也会触发停机。

## 怎样判断能否接收请求？

`r.Snapshot().State == app.Running` 表示已经放行。构造和启动时为 `Starting`，停止接收新业务时进入 `Stopping`。`Run` 结束后为 `Stopped`，通过返回值或快照中的 `Err` 判断退出是否成功。

运行状态只反映应用的生命周期。数据库等依赖的首次连通性检查放在[构造时](composition.md)。运行期间的请求错误和消息积压可通过业务日志和组件指标排查。

## 停机为什么超时？

1. 看 `Shutdown.Elapsed` 和 `Shutdown.Remaining`，确认[停机时限](lifecycle.md)还剩多少。
2. 看各资源的 `Inflight` 和 `Tasks`。前者是尚未交还的工作单元数，后者是尚未退出的常驻任务数。
3. 看 `Blockers` 里的资源、阶段和原因。例如 `stop.tasks` 表示到了停止期限，仍有常驻任务没有退出。`Resources` 标出哪些资源已释放、释放失败或被保护。

## 怎样接入 Prometheus？

在自己的监控接口调用 `metrics.WritePrometheus(w, r.Snapshot())`，检查返回的错误。框架负责输出文本，监听地址和访问权限由项目设置。

| 关注的问题 | 常用指标 |
| --- | --- |
| 能否接收请求 | `app_ready` |
| 哪些任务还没结束 | `app_inflight`、`app_tasks` |
| 停机花了多久 | `shutdown_duration_seconds`、`shutdown_remaining_seconds` |
| 还有哪些资源受保护 | `resource_state`、`shutdown_protected_resources` |

完整指标和标签见 [Prometheus 导出代码](../metrics/prometheus.go)。更多状态字段见[应用快照](../app/snapshot.go)。

## 如何在本地验证？

在仓库根目录运行下面的示例，按 Ctrl+C 停止。想先检查资源和示例代码，可以运行 `go test ./app ./examples`。

| 示例 | 命令 | 预期结果 |
| --- | --- | --- |
| [标准库 HTTP](../examples/minimal-http/main.go) | `go run ./examples/minimal-http` | 访问 `http://127.0.0.1:8080/health` 返回 204 |
| [HTTP 服务](../examples/standard/main.go) | `go run ./examples/standard` | 访问 `http://127.0.0.1:8081/hello` 返回 hello |
| [后台任务](../examples/worker/main.go) | `go run ./examples/worker` | 每秒输出一次 `tick` |

扩展可通过 `meter.From(ctx)` 获取应用的指标对象。脱离运行时的调用可能返回 nil。用 `Add` 记录计数，`Set` 更新当前值，`Observe` 注册只读取内存的回调。导出时指标统一带 `component_` 前缀。指标名使用固定的字母、数字和下划线，不写入用户或请求标识。
