# 幂等与事件投递升级说明

从 v1.0.2-rc.4 或使用同版表结构的服务升级时，按实际启用的表选择脚本。新库直接执行相应数据库目录内的 `t_sys_biz.sql` 和 `t_sys_event.sql`，按需建表。对已有表执行 `CREATE TABLE IF NOT EXISTS` 不会升级字段。

| 已有表 | MySQL 8.4 | PostgreSQL 16 |
| --- | --- | --- |
| 业务幂等表 | [001_biz_id_case.sql](mysql/migrations/001_biz_id_case.sql) | 无需迁移 |
| 事件表 | [002_event_delivery.sql](mysql/migrations/002_event_delivery.sql) | [001_event_delivery.sql](pgsql/migrations/001_event_delivery.sql) |

## 上线顺序

1. 备份相关表，在每个使用幂等或事件功能的库核对表结构。MySQL 修改排序规则时可能重建索引，需预留维护时间。
2. 暂停相关写入、消费、重投和回收任务，等待旧实例退出。旧实例的删除和回写没有版本条件，新旧实例同时工作仍可能覆盖新状态。
3. 在目标库执行适用脚本。admin 自带的 `001_biz_id_case_mysql.sql` 与上表的 MySQL 幂等脚本等效，同一库只执行一份。MySQL 事件脚本只执行一次，若中断，先检查各表已完成的变更，再补齐剩余语句。
4. 检查 MySQL 的 `biz_id`、`biz_sub_id`、事件表的 `service_name` 和 `event_id` 使用 `utf8mb4_0900_bin`。确认发件箱已有 `fetch_token`、收件箱死信已有 `revision`，再启动新版本。原有 FETCHED 行可以等待超时回收，重新认领后才有新标识。

升级后大小写不同的键会分别执行。迁移不会自动补偿历史上已跳过的请求或事件，重放前应核对业务记录。若准备回退，先检查旧排序规则下的唯一键冲突。

## 已完成上述迁移的项目

本次修复不增加表结构变更，已迁移的库无需重跑 SQL。

- 幂等结果含小数、科学计数或超出 int64 范围的整数时，`t_sys_biz.response_data` 使用带行 ID 的版本化 JSON 封装保存原文。框架读库时自动解封，Redis 仍缓存业务 JSON。新版本兼容历史快照，已经舍入的数值无法自动还原。旧版本无法解封新快照，共用该表的实例需一起升级。直接读取此列的程序请改用 `Repository.FindByKey`，回退前先核对已写入的新快照。
- 结果缓存无法解码时，幂等守卫在锁内查证数据库。已完成记录可回放并修复缓存，嵌套事务不会提前写缓存。若找不到已完成记录，请核查业务与幂等表，框架不会据此重新执行业务。
- 幂等结果缓存和锁分别使用 `sysbiz:result:v3:` 和 `idempotency:lock:v3:`，旧缓存按原 TTL 过期。新旧锁键不同，先停止旧实例的幂等请求并等待在途事务结束，再切换所有实例。无需清空 Redis。
- `NewGuard` 默认按 MySQL 或 PostgreSQL 连接信息隔离。自定义连接无法推导数据源时，保留锁并回源幂等表，跳过结果缓存。同一库有多个地址，或相同地址在不同环境指向不同库时，用 `NewGuardWithNamespace` 显式指定稳定名称。同一业务库的实例使用相同名称，独立库使用不同名称。
- 收件箱死信按服务名和事件 ID 判断是否重复。再次失败会恢复同一事件已经软删除的死信。无关的主键冲突会保留消息等待重试，持续冲突时检查 ID 生成器。

## 直接使用框架接口的项目

- 本地事务执行器与事件组件需要共用同一个 `*gorm.DB` 根句柄。自定义执行器在事务回调中用 `tx.WithContext(ctx, root, gtx)` 绑定实际事务。缺少绑定时收件箱拒绝执行业务并保留消息。
- 复用配置注册表时，未填写字段从注册时的默认值加载。长期运行的服务应持有 `LoadConfig` 返回的配置快照。自定义配置段跨段校验通过传入的 `cfg` 读取本轮值。
- 对象存储上传的键最多去掉一个前导斜杠。旧版本上传 `//video.mp4` 可能把实际的 `bucket//video.mp4` 记录为 `bucket/video.mp4`。历史地址无法自动区分两个对象。删除或修订历史记录前，先用原始上传日志、对象清单和内容校验值确认实际键。
- 配置文件只允许一个 YAML 文档，根键不能带首尾空白。定时任务拒绝非正的 `@every` 间隔和调度器算不出下次执行时间的计划。
- `OutboxRepo.MarkFetchedBatch` 返回 `(ids, token, err)`。仅处理返回的 ID，入队失败时用该次 token 调用 `RestorePendingBatch`。出队后先调用 `BeginDelivery(ctx, id, token)`，报错或返回空令牌时跳过发送。成功后使用返回的新令牌调用 `MarkSentSuccess` 或 `MarkSentFail`。内置发件箱已自动处理。在途发送超时或发送后回写失败仍可能重复投递，消费端需按事件 ID 幂等。
- Kafka 订阅使用 `kafkaadapter.Wrap(receiver, handler)`，将 `wire.Retry` 映射到 `kafka.ConsumeRetryManaged`。自行包装消费者时要保留该结果，不提交位点。普通 `kafka.Retry()` 仍受 `MaxHandlerRetries` 限制。消费与事务上下文有效时，业务子请求超时计入收件箱重试次数。上限为 0 时首次业务失败即进入死信，-1 仍为无限重试。停机、失锁或事务本身超时不耗用业务重试次数。
- `OpsHash4Set` 对非空字段传入零 TTL 会调用 `PERSIST`，取消整个 Hash 的旧过期时间。需要过期的调用请传正 TTL。请确认 Redis 允许执行 `PERSIST`。字段集合为空时仍不修改数据和 TTL。
- 数据库首次探活使用启动上下文，MySQL 连接按 MySQL 8 的默认能力初始化，跳过不受上下文约束的版本探测。
- 工作池的 `Close` 和 `Wait` 等待已接收任务退出。任务应响应上下文取消。插件超时未退出时，运行时保留该节点及其资源依赖，独立分支继续清理。

## 消息保留与可靠投递

- 收件箱重试计数使用 `event:receiver:retry:` 前缀，按字节长度区分服务名、实际主题、投递位点，最后追加事件 ID。Kafka 位点采用 `kafka:<partition>:<offset>`。
- Kafka 拉取或提交单次请求超时时，只要消费上下文有效，就退避后重试同一操作。持续故障可能阻塞消费，需监控积压。轮询任务的锁工厂、取锁和释放异常也会触发退避。
- 过期清理启动前会统一校验已启用的任务。删除时复查服务、保留期限和活动死信引用，发件箱还会复查发送状态。手工清理可使用 `InboxRepo.DeleteConsumedBefore` 和 `OutboxRepo.DeleteSentSuccessBefore`。通用 `DeleteBatch` 仍按主键硬删除。
- Redis Stream 消费者通过 Lua 脚本核对待确认记录的消费者和投递次数。除原有命令外，需允许 `XPENDING`、`EVALSHA` 和 `EVAL`。源流和死信流需在同一 Redis 实例。死信写入与确认在同一脚本中完成，写入失败时消息保留待确认。`__rs_meta` 记录本次来源，二次转存时 `__rs_origin` 保留首跳来源。
- 超过 3000 个字段的消息转死信时保留顶层 `payload` 和来源，`__rs_meta` 中的 `packed` 为 true。其余字段存入 `__rs_fields_v1`，格式为 JSON 数组，每项包含键和值各自的 Base64 编码。框架读取时自动还原。直接读取死信的工具和旧版消费者需要适配。业务字段请避开上述三个 `__rs_` 保留名称。
- `redis_stream.default_maxlen` 未配置时由 100000 改为 0。普通流和死信流默认均不按长度裁剪，防止消费停顿时丢失未读或待重试的消息。`XACK` 只确认消费，不删除正文。请按写入速率、记录大小和保留时间规划容量，监控 Redis 内存、流长度、各组积压和待确认数量。定期清理前要确认所有相关消费组的进度和待确认记录。显式配置正数仍按近似长度裁剪，可能删除未读或待重试的消息。
- HTTP 访问记录使用 Redis Stream 时，新建消费组默认从最早保留的记录开始。若只接收建组后写入的记录，设置 `http_record.consumer.stream_start` 为 `"$"`。现有消费组继续沿用原进度，通用 Redis Stream 消费组的默认起点不变。
- Redis Stream 消费期间遇到 `NOGROUP` 时，框架会尝试从 `0` 重建丢失的组，即使首次建组使用了 `"$"`。进度丢失时可能重放仍保留的历史消息，消费者需保证幂等。计划删除消费组时，先停止订阅该组的所有实例。同一消费者会在本批处理和确认结束后再认领待重试消息。不同实例仍可能重复处理耗时过长的消息。
- 发件箱和死信重投依赖 `wire.Transport` 的同步确认。Kafka 接入使用 `kafkaadapter.Transport{Sender: pub}`，`kafka.required_acks` 可用默认值 `-1` 或 `1`。普通 Kafka 发布可设为 `0`，事件调度器拒绝使用无确认传输。独立构造事件组件时，确认能力校验失败返回 `wire.ErrAckRequired`。
- 托管 Stream 订阅要求外借 Redis 客户端设置 `ContextTimeoutEnabled: true`，直接复用原客户端的命令钩子。暂停时先提交已处理消息，恢复时重新核对余下消息的归属与投递代次。
- 仅当相同服务和事件 ID 的有效记录已存在时，发件箱才返回重复发布错误。内部主键冲突和已软删除的记录会返回写入错误，请排查 ID 生成器或核对历史记录后再处理。
- 自行重投收件箱死信时，将读取的快照传给 `InboxDlqRepo.UpdateRetryIfCurrent`。返回 `false, nil` 表示已无匹配记录，放弃本次回写。旧接口 `UpdateRetry` 仅能递增初始版本的重试次数，遇到更新版本时跳过写入。
- Kafka 管理器的 `Close` 和 `CloseContext` 从开始关闭起拒绝新的 `Start`，返回 `kafka.ErrConsumerManagerClosed`。需保留管理器时使用 `StopAll`。每次调用处理器都提供独立的消息键、正文和消息头副本，重试使用原始内容。
- 事件组件的 `Start` 拒绝已取消的上下文。父上下文结束后可以用有效上下文重新启动，独立模式会等待上一次的轮询退出。显式调用 `Close` 后若需要重新运行，请创建新组件。开启 `event.inbox_scheduler_enabled` 且 `inbox_replay: off` 时须一并开启收件箱清理。`auto` 模式下没有实际任务的调度插件会列入 `Plan.Skipped`。

## 事务、持锁与服务生命周期

- 幂等守卫的仓储和本地事务执行器必须使用同一个 `*gorm.DB` 根句柄。业务仓储也要使用该句柄。若上下文通过 `tx.WithContext` 在同一连接池的派生 `Session` 上绑定了外层事务，`Execute` 会在回放缓存前拒绝调用。独立连接池仍按各自的根句柄处理。请勿用 GORM 事务对象构造守卫和执行器，否则保存点可能被误当作提交点。已有事务应使用 `ExecuteInTx`。自定义执行器须在回调上下文中绑定仓储根句柄对应的实际事务。绑定不匹配会返回 `idempotency.ErrTransactionMismatch`。
- 要求发件箱随业务提交时使用 `Publisher.PublishInTx`。缺少绑定、绑定到普通连接或根句柄错配时返回 `event.ErrTransactionMismatch`。`Publish` 在没有任何事务绑定的上下文中仍可独立发布，一旦有事务绑定则执行同样的校验。直接创建 `outbox.NewProcessor` 时，发件箱、死信仓储和执行器也必须共用同一数据库根句柄。
- 启用看门狗时，持锁上下文按最近一次确认的租期和 `MaxHoldDuration` 中较早的截止时间取消。续期结果过晚时也按失锁处理。业务应响应取消，关键写入仍需使用条件更新或版本校验。
- 启动入口已切换至 `boot/app`。`Check` 全部通过前 HTTP 返回 503，停机时先关闭准入，再依次排空、停止并释放资源。移除 `http.shutdown_timeout_seconds`，总预算通过 `app.Options.ShutdownTimeout` 设置。插件契约、路由与消息订阅示例见 [README](../README.md)。
- 日志滚动器重启时按配置时区和非空活跃文件的最后修改时间确定归档日期。异步日志刷新时，入队和等待写入共用调用方给出的总时限。
