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

- 幂等结果缓存和锁分别使用 `sysbiz:result:v3:` 和 `idempotency:lock:v3:`，旧缓存按原 TTL 过期。新旧锁键不同，先停止旧实例的幂等请求并等待在途事务结束，再切换所有实例。无需清空 Redis。
- `NewGuard` 默认按 MySQL 或 PostgreSQL 连接信息隔离。自定义连接无法推导数据源时，保留锁并回源幂等表，跳过结果缓存。同一库有多个地址，或相同地址在不同环境指向不同库时，用 `NewGuardWithNamespace` 显式指定稳定名称。同一业务库的实例使用相同名称，独立库使用不同名称。
- 收件箱死信按服务名和事件 ID 判断是否重复。再次失败会恢复同一事件已经软删除的死信。无关的主键冲突会保留消息等待重试，持续冲突时检查 ID 生成器。

## 直接使用框架接口的项目

- 本地事务执行器与事件组件需要共用同一个 `*gorm.DB` 根句柄。自定义执行器在事务回调中用 `tx.WithContext(ctx, root, gtx)` 绑定实际事务。缺少绑定时收件箱拒绝执行业务并保留消息。
- 复用配置注册表时，未填写字段从注册时的默认值加载。长期运行的服务应持有 `LoadConfig` 返回的配置快照。自定义配置段跨段校验通过传入的 `cfg` 读取本轮值。
- 对象存储上传的键最多去掉一个前导斜杠。旧版本上传 `//video.mp4` 可能把实际的 `bucket//video.mp4` 记录为 `bucket/video.mp4`。历史地址无法自动区分两个对象。删除或修订历史记录前，先用原始上传日志、对象清单和内容校验值确认实际键。
- `OutboxRepo.MarkFetchedBatch` 现在返回 `(ids, token, err)`。每次仅处理返回的 ID，将该次 token 作为最后一个参数传给 `MarkSentSuccess`、`MarkSentFail` 或 `RestorePendingBatch`。使用框架内置发件箱时已自动处理。认领标识保护状态回写，消息仍可能重复送达，消费端需按事件 ID 幂等。
- `Receiver.WrapHandler` 的重试结果为 `kafka.ConsumeRetryManaged`。自行包装消费者时要保留该结果，不提交位点。普通 `kafka.Retry()` 仍受 `MaxHandlerRetries` 限制。持续超时和基础设施故障可能阻塞消费，需关注消费积压和死信。
- 数据库首次探活使用启动上下文，MySQL 连接按 MySQL 8 的默认能力初始化，跳过不受上下文约束的版本探测。
- 工作池的 `Close` 和 `Wait` 等待已接收任务退出。任务应响应上下文取消。插件关闭超时后会继续异步通知其余插件，超时返回时清理可能仍在执行。

## 消息保留与可靠投递

- `redis_stream.default_maxlen` 未配置时由 100000 改为 0。普通流和死信流默认均不按长度裁剪，防止消费停顿时丢失未读或待重试的消息。`XACK` 只确认消费，不删除正文。请按写入速率、记录大小和保留时间规划容量，监控 Redis 内存、流长度、各组积压和待确认数量。定期清理前要确认所有相关消费组的进度和待确认记录。显式配置正数仍按近似长度裁剪，可能删除未读或待重试的消息。
- HTTP 访问记录使用 Redis Stream 时，新建消费组默认从最早保留的记录开始。若只接收建组后写入的记录，设置 `http_record.consumer.stream_start` 为 `"$"`。现有消费组继续沿用原进度，通用 Redis Stream 消费组的默认起点不变。
- 事件发件箱和死信重投要求 Kafka 同步发送等待 broker 确认。`kafka.required_acks` 可用默认值 `-1` 或 `1`。普通 Kafka 发布仍可设为 `0`，将这种发布者注入事件组件会返回 `kafka.ErrBrokerAckRequired`。自定义事件发布者和包装器需要实现 `WaitsForAck() bool`，只在同步发送确实等待确认时返回 `true`。
- 仅当相同服务和事件 ID 的有效记录已存在时，发件箱才返回重复发布错误。内部主键冲突和已软删除的记录会返回写入错误，请排查 ID 生成器或核对历史记录后再处理。
- 自行重投收件箱死信时，将读取的快照传给 `InboxDlqRepo.UpdateRetryIfCurrent`。返回 `false, nil` 表示已无匹配记录，放弃本次回写。旧接口 `UpdateRetry` 仅能递增初始版本的重试次数，遇到更新版本时跳过写入。

## 事务、持锁与服务生命周期

- 幂等守卫的仓储和本地事务执行器必须使用同一个 `*gorm.DB` 根句柄。即使连接池相同，派生的 `Session` 也不能代替该句柄。自定义执行器须在回调上下文中绑定仓储根句柄对应的实际事务。绑定不匹配会返回 `idempotency.ErrTransactionMismatch`。
- 启用看门狗时，持锁上下文按最近一次确认的租期和 `MaxHoldDuration` 中较早的截止时间取消。续期结果过晚时也按失锁处理。业务应响应取消，关键写入仍需使用条件更新或版本校验。
- 在所有 `OnReady` 钩子成功前，HTTP 端口已监听，所有请求返回 503，业务处理器不会运行。就绪钩子不能依赖本服务的 HTTP 请求成功。排空钩子失败后仍会执行后续清理，`RunContext` 会合并返回排空、停机与资源释放错误。
