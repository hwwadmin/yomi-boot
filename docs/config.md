# 配置文件

[返回使用指南](guide.md)

## 我的项目需要配置文件吗？

已有路由或只跑后台任务时，可以用 `app.New(app.Options{})`，把参数直接写进 Go 代码。没有注册配置段，也没有指定文件路径时，框架不会读配置文件。见[最小 HTTP 服务](../examples/minimal-http/main.go)和[定时任务](../examples/worker/main.go)。

使用标准 HTTP 服务时，`boot.New` 已经注册了常用插件和配置段，需要一份 YAML。可以从下面的本地配置开始。

```yaml
app:
  name: orders
  env: local
  timezone: UTC
http:
  port: 8081
log:
  dir: ./logs
  rotation:
    max_size_mb: 10
    retention_days: 1
    max_backups: 2
    max_total_mb: 50
```

把文件保存为 `config/dev.yml`。同一台机器上运行多个服务时，端口和日志目录也要分开。

## 框架会读哪个文件？

1. 设置了 `app.Options.ConfigPath` 就读指定文件。相对路径从进程的工作目录算起。
2. 已注册配置段、没有指定路径时，按环境变量 `YOMI_CONFIG` 选择 `config/local.yml`、`config/dev.yml` 或 `config/prod.yml`。未设置或值不匹配时使用 `dev.yml`。

`app.env` 是应用信息。切换配置文件请设置 `YOMI_CONFIG` 或 `ConfigPath`。

同一个进程里可以运行多个应用。每个应用有自己的日志、时区、脱敏规则和响应编码器。获取应用时区用 `base.Location`，框架不会修改 Go 的全局时区 `time.Local`。见[多实例测试](../boot/isolation_test.go)。

## 配置报错时先查什么？

- **检查字段名**。每个文件只放一份 YAML，顶层字段名不能带首尾空格。检查是否拼错了字段或忘记用 `b.Section(...)` 注册配置段。
- **检查开关的值**。用 `true` 或 `false`，字符串形式也可以，忽略大小写。可选开关填 `null` 等同于省略。`yes`、数字和空字符串会报错。
- **检查环境变量是否为空**。例如 `enabled: ${COLLECT:true}` 只在变量不存在时使用默认值。字符串列表可写成 YAML 数组，也可用逗号分隔的环境变量。
- **确认插件已注册**。打开开关后要有插件提供对应功能。刚删过插件时，检查是否还保留了相关配置，见[增删和替换插件](plugins.md)。
