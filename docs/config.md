# 配置文件

[返回使用指南](guide.md)

## 我的项目需要配置文件吗？

已有路由或只跑后台任务时，可以直接调用 `app.New(opts, start)`。只有显式调用 `config.Load` 才读取 YAML。见[最小 HTTP 服务](../examples/minimal-http/main.go)和[定时任务](../examples/worker/main.go)。

标准 HTTP 服务可以用 `boot.Config` 接收配置。

```go
var cfg boot.Config
if err := config.Load("", cfg.Sections()...); err != nil {
    return err
}
```

可以从下面的本地配置开始。

```yaml
app:
  name: orders
  env: local
  timezone: UTC
http:
  host: ""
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

`http.host` 可省略，默认值为 `""`。省略或留空时，上例仍监听 `:8081`，接收来自所有本机网络接口的连接。只允许本机通过 IPv4 访问时，设置 `host: "127.0.0.1"`。使用 IPv6 回环地址时，填写 `host: "::1"`，框架会自动拼成 `[::1]:8081`。端口始终由 `http.port` 指定。

## 框架会读哪个文件？

`config.Load` 的第一个参数是文件路径。相对路径从进程工作目录算起。传空字符串时，按环境变量 `YOMI_CONFIG` 选择 `config/local.yml`、`config/dev.yml` 或 `config/prod.yml`。未设置或值不匹配时使用 `dev.yml`。`app.env` 只记录应用环境。

## 加入业务配置

给业务配置类型实现 `Validate() error`。用 `sections := append(cfg.Sections(), config.Bind("biz", &biz))` 加上业务字段，再调用 `config.Load(path, sections...)`。所有配置段都校验成功后才更新目标。重复加载同一组绑定会沿用绑定时的默认值。并发加载时为每个应用使用独立的配置变量。需要跨段校验时，加载成功后直接比较对应字段，再决定是否打开连接。

同一个进程里可以运行多个应用。每个应用有自己的日志、时区、脱敏规则和响应编码器。获取应用时区用 `base.Open` 返回的 `Location` 字段，框架不会修改 Go 的全局时区 `time.Local`。见[多实例测试](../boot/isolation_test.go)。

## 配置报错时先查什么？

- **检查字段名**。每个文件只放一份 YAML，顶层字段名不能带首尾空格。检查是否拼错了字段或忘记用 `config.Bind` 绑定配置段。
- **检查开关的值**。用 `true` 或 `false`，字符串形式也可以，忽略大小写。可选开关填 `null` 等同于省略。`yes`、数字和空字符串会报错。
- **检查环境变量是否为空**。例如 `enabled: ${COLLECT:true}` 只在变量不存在时使用默认值。字符串列表可写成 YAML 数组，也可用逗号分隔的环境变量。
- **检查应用入口**。配置开关只影响启动代码中的显式分支。新增功能时检查对应的[构造函数调用](composition.md)。
