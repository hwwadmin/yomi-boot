-- 存量 MySQL 8.4 事件表。停止事件收发后执行一次，新库直接使用 t_sys_event.sql。
ALTER TABLE `t_sys_event_inbox`
    MODIFY COLUMN `service_name` varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '归属业务系统名称',
    MODIFY COLUMN `event_id`     varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '事件ID（全局唯一，用于幂等校验）';

ALTER TABLE `t_sys_event_outbox`
    MODIFY COLUMN `service_name` varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '归属业务系统名称',
    MODIFY COLUMN `event_id`     varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '事件ID（全局唯一）',
    ADD COLUMN `fetch_token`  varchar(36)  NOT NULL DEFAULT '' COMMENT '本轮认领标识';

ALTER TABLE `t_sys_event_outbox_dlq`
    MODIFY COLUMN `service_name`    varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '归属业务系统名称';

ALTER TABLE `t_sys_event_inbox_dlq`
    MODIFY COLUMN `service_name` varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '归属业务系统名称',
    MODIFY COLUMN `event_id`     varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '事件ID（全局唯一）',
    ADD COLUMN `revision`     bigint       NOT NULL DEFAULT 0 COMMENT '再次转入死信时递增';
