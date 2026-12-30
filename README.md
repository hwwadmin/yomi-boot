# yomi-boot

轻量级 Go 应用框架，负责配置、插件装配、健康检查、任务准入和优雅停机。

## 快速接入

| 需求 | 从这里开始 |
| --- | --- |
| 已有 `http.Handler`，只托管监听和退出 | [最小 HTTP 服务](examples/minimal-http/main.go) |
| 使用标准 HTTP 预设 | [装配路由](examples/standard/main.go) 和 [配置](examples/standard/config.yml) |
| 运行后台任务 | [Worker](examples/worker/main.go) |
| 为应用提供资源 | [自定义插件](examples/custom-plugin/main.go) |

本地开发时可在业务项目所在的 Go 工作区用 `go work use` 加入本仓库。

基础设施扩展在 [yomi-boot-infra](https://github.com/hwwadmin/yomi-boot-infra) 按模块提供，由应用显式选择。

[使用指南](docs/guide.md)

## 开源声明

本项目采用 [Apache License 2.0](LICENSE) 开源。

Copyright 2026 zwei
