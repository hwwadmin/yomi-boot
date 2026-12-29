# yomi-boot 使用指南

第一次接入已有 Go 项目，先看[快速接入](../README.md#快速接入)。下面按你要做的事选一篇就行。

## 开发业务

| 我想做什么 | 看哪篇 |
| --- | --- |
| 选择配置文件、设置环境变量、初始化数据库 | [配置文件和数据库](config.md) |
| 复用已有路由、添加 Gin 中间件、记录请求 | [HTTP 服务和 Gin 中间件](http.md) |
| 定时执行任务、收发 Kafka 或 Redis Stream 消息 | [后台任务和消息消费](workers.md) |
| 保存订单时一起写入待发事件，避免重复处理 | [业务事件和可靠投递](events.md) |

## 定制框架和排查问题

| 我想做什么 | 看哪篇 |
| --- | --- |
| 关掉不用的功能，换成项目自己的实现 | [增删和替换插件](plugins.md) |
| 写一个插件，让多个模块共用它 | [编写插件](plugin-development.md) |
| 了解启动顺序，让服务退出前处理完手头的请求 | [应用怎样启动和停机](lifecycle.md) |
| 排查启动失败、HTTP 503、停机超时，查看监控指标 | [健康检查和故障排查](diagnostics.md) |
| 核对事务、幂等、消息重试和锁的使用细节 | [组件使用注意事项](operations.md) |

[返回项目首页](../README.md) · [本地验证](diagnostics.md#如何在本地验证) · [示例代码](../examples) · [分布式扩展](https://github.com/hwwadmin/yomi-boot-cloud)
