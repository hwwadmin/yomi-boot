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

升级后大小写不同的键会分别执行。Redis 结果缓存切换至 `sysbiz:result:v2:`，旧缓存按原 TTL 过期。迁移不会自动补偿历史上已跳过的请求或事件，重放前应核对业务记录。若准备回退，先检查旧排序规则下的唯一键冲突。

## 直接使用框架接口的项目

- `OutboxRepo.MarkFetchedBatch` 现在返回 `(ids, token, err)`。每次仅处理返回的 ID，将该次 token 作为最后一个参数传给 `MarkSentSuccess`、`MarkSentFail` 或 `RestorePendingBatch`。使用框架内置发件箱时已自动处理。认领标识保护状态回写，消息仍可能重复送达，消费端需按事件 ID 幂等。
- `Receiver.WrapHandler` 的重试结果为 `kafka.ConsumeRetryManaged`。自行包装消费者时要保留该结果，不提交位点。普通 `kafka.Retry()` 仍受 `MaxHandlerRetries` 限制。持续超时和基础设施故障可能阻塞消费，需关注消费积压和死信。
- 数据库首次探活使用启动上下文，MySQL 连接按 MySQL 8 的默认能力初始化，跳过不受上下文约束的版本探测。
- 工作池的 `Close` 和 `Wait` 等待已接收任务退出。任务应响应上下文取消。插件关闭超时后会继续异步通知其余插件，超时返回时清理可能仍在执行。
