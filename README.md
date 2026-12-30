# yomi-boot

轻量级 Go 应用框架，负责单进程应用的配置、启动、任务准入和优雅停机。应用通过 Go 构造函数显式传递依赖。

## 快速接入

| 需求 | 从这里开始 |
| --- | --- |
| 已有 `http.Handler`，只托管监听和退出 | [最小 HTTP 服务](examples/minimal-http/main.go) |
| 使用标准 HTTP 预设 | [装配路由](examples/standard/main.go) 和 [配置](examples/standard/config.yml) |
| 运行后台任务 | [Worker](examples/worker/main.go) |
| 管理资源的启动和释放 | [组合与托管](docs/composition.md) |

本地开发时可在业务项目所在的 Go 工作区用 `go work use` 加入本仓库。

基础设施扩展在 [yomi-boot-infra](https://github.com/hwwadmin/yomi-boot-infra) 按模块提供，由应用显式选择。

[使用指南](docs/guide.md)

## 源码导航

| 职责 | 目录 |
| --- | --- |
| 生命周期、资源托管和任务准入 | [app](app) · [task](task) |
| 启动预设、进程信号和应用基础服务 | [boot](boot) · [boot/base](boot/base) |
| 配置加载、应用信息和错误处理 | [config](config) · [appctx](appctx) · [errs](errs) |
| HTTP 服务、路由和中间件 | [web](web) · [web/httpserver](web/httpserver) · [web/router](web/router) · [web/middleware](web/middleware) |
| 日志、脱敏和链路追踪 | [logger](logger) · [masking](masking) · [traceid](traceid) |
| 组件指标采集和 Prometheus 导出 | [metrics/meter](metrics/meter) · [metrics](metrics) |

## 开源声明

本项目采用 [Apache License 2.0](LICENSE) 开源。

Copyright 2026 zwei
