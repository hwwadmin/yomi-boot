-- 存量 MySQL 8.4 幂等表。仅在已有表上运行，保留原唯一索引。
ALTER TABLE t_sys_biz
    MODIFY COLUMN `biz_id` varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '业务全局ID（一次 Saga/业务意图）',
    MODIFY COLUMN `biz_sub_id` varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL COMMENT '业务子ID（单次领域写调用）';
