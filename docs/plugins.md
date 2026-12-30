# 增删和替换插件

[返回使用指南](guide.md)

## 选择预设

- `app.New` 创建空的构建器。纯 Worker 按需注册配置段和插件。
- `boot.New` 注册 [基础插件](../boot/base/base.go)、[HTTP 中间件](../boot/middleware.go)、路由引擎和监听器。应用通过 `web.Wire` 提供路由。
- `boot.Run` 适合只需要增加定义的 HTTP 服务。

所有变更应在 `Build` 或 `boot.Serve` 前完成。同一构建器只能构建一次。

从旧版插件声明迁移时，应用与基础设施模块应一起升级。配置文件中的开关名称保持不变。

| 原写法 | 当前写法 |
| --- | --- |
| `Configured` 自动承担 `section.enabled` | 负责该开关的插件追加 `.ActivatedBy("section.enabled")`。仅读取配置的插件可删掉空的 `.ActivatedBy()` |
| `def.Context` | `def = def.WithOptional(base.Log.Port())` 或直接声明 `Spec.Optional` |
| `Spec.Enabled`、`Fallback`、`OnDemand` | 选择一个 [Spec.Mode](plugin-development.md#直接编写-spec)，手写正常插件要显式设为 `plugin.ModeEnabled` |
| `Spec.After`、`CloseBefore`、`Constraints`、`RunIfAvailable`、`IntakeBlock` | 同名字段移至 `Spec.Advanced`。诊断用的 `Plan().Steps` 字段保持不变 |

## 修改装配

| 要做的事 | 调用 | 要留意的地方 |
| --- | --- | --- |
| 加一个插件 | `b.Use(def)` | 插件 ID 不能重复 |
| 只换实现 | `b.ReplaceImplementation(id, factory)` | 保留原来的开关、依赖和输出，停用时的备用实现也保留 |
| 连依赖或开关一起改 | `b.Replace(id, def)` | 新定义必须同名，自己声明开关、依赖和输出。之前单独换过的实现会被覆盖 |
| 删掉插件 | `b.Remove(id)` | 检查是否还有其他插件需要它 |
| 删掉配置段 | `b.RemoveSection(key)` | 没有其他插件使用这段配置时再删，并同步清理 YAML |

## 改完怎样检查？

调用 `b.Build(ctx)` 就能检查配置和依赖，内置插件此时还不会连接数据库或消息服务。构建成功后，`r.Plan().Steps` 列出选中的插件，`r.Plan().Skipped` 说明其他插件为什么被跳过。

如果提示缺少依赖，先看报错里哪个插件需要这项功能。替换实现时要继续提供它需要的[接口](../boot/base/keys.go)。要定义新接口，见[编写插件](plugin-development.md)。
