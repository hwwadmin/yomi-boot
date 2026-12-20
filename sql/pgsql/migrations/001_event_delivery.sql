-- 存量 PostgreSQL 事件表。停止事件收发后执行，新库直接使用 t_sys_event.sql。
BEGIN;
ALTER TABLE t_sys_event_outbox ADD COLUMN IF NOT EXISTS fetch_token VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE t_sys_event_inbox_dlq ADD COLUMN IF NOT EXISTS revision BIGINT NOT NULL DEFAULT 0;
COMMENT ON COLUMN t_sys_event_outbox.fetch_token IS '本轮认领标识';
COMMENT ON COLUMN t_sys_event_inbox_dlq.revision IS '再次转入死信时递增';
COMMIT;
