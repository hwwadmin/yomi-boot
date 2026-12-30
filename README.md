# yomi-boot

一个 Go 应用框架，负责配置、插件装配、健康检查、任务准入和优雅停机。标准 HTTP 预设基于 `net/http`。已有路由和纯 Worker 也可直接使用 `app`。开发环境需要 Go 1.26 或更高版本。

## 快速接入

在仓库根目录运行 `go run ./examples/standard`，访问 `http://127.0.0.1:8081/hello`，按 Ctrl+C 停机。这个示例只配置应用信息、HTTP 和日志。

| 需求 | 从这里开始 |
| --- | --- |
| 已有 `http.Handler`，只托管监听和退出 | [最小 HTTP 服务](examples/minimal-http/main.go) |
| 使用标准 HTTP 预设 | [装配路由](examples/standard/main.go) 和 [配置](examples/standard/config.yml) |
| 运行后台任务 | [Worker](examples/worker/main.go) |
| 为应用提供资源 | [自定义插件](examples/custom-plugin/main.go) |

本地开发时可在业务项目所在的 Go 工作区用 `go work use` 加入本仓库。基础设施扩展在 [yomi-boot-infra](https://github.com/hwwadmin/yomi-boot-infra) 按模块提供，由应用显式选择。独立使用框架只需本仓库。

## 包与依赖

- `boot` 提供标准 HTTP 预设，`boot/base` 提供应用信息、时区、日志和脱敏的装配。
- [capability](capability/key.go) 只依赖标准库，提供类型化资源键、端口和资源组。`plugin` 负责装配与生命周期，`app` 管理运行时，`task` 负责准入和执行上下文。
- `web` 管理 HTTP 路由、响应与中间件，`web/httpserver` 可独立接管监听器。
- `metrics` 导出快照，`metrics/meter` 供插件按应用记录指标。

运行 `make check-release` 关闭工作区，检查模块清单并执行 `go vet` 和全量测试。测试无需 Docker。

[使用指南](docs/guide.md) · [Apache 2.0 许可证](LICENSE)
