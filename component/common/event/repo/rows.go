package repo

import (
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/event/model"
)

const inboxInsert = `INSERT INTO t_sys_event_inbox (
    id, service_name, event_id, topic, payload,
    create_time, create_by, update_time, update_by, delete_time, delete_by
) VALUES `
const inboxTuple = "(?,?,?,?,?,?,?,?,?,?,?)"

func inboxArgs(r *model.SysEventInbox) []any {
	now := time.Now()
	if r.CreateTime.IsZero() {
		r.CreateTime = now
	}
	if r.UpdateTime.IsZero() {
		r.UpdateTime = now
	}
	return []any{
		r.ID, r.ServiceName, r.EventID, r.Topic, r.Payload,
		r.CreateTime, r.CreateBy, r.UpdateTime, r.UpdateBy, r.DeleteTime, r.DeleteBy,
	}
}

const inboxDlqInsert = `INSERT INTO t_sys_event_inbox_dlq (
    id, service_name, event_id, topic, payload, error_msg, revision,
    retry_count, retry_last_time, retry_after_time,
    create_time, create_by, update_time, update_by, delete_time, delete_by
) VALUES `
const inboxDlqTuple = "(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"

func inboxDlqArgs(r *model.SysEventInboxDlq) []any {
	now := time.Now()
	if r.CreateTime.IsZero() {
		r.CreateTime = now
	}
	if r.UpdateTime.IsZero() {
		r.UpdateTime = now
	}
	return []any{
		r.ID, r.ServiceName, r.EventID, r.Topic, r.Payload,
		r.ErrorMsg, r.Revision, r.RetryCount, r.RetryLastTime, r.RetryAfterTime,
		r.CreateTime, r.CreateBy, r.UpdateTime, r.UpdateBy, r.DeleteTime, r.DeleteBy,
	}
}

const inboxDlqSelect = `SELECT id, service_name, event_id, topic, COALESCE(payload, ''), COALESCE(error_msg, ''), revision,
    retry_count, retry_last_time, retry_after_time,
    create_time, create_by, update_time, update_by, delete_time, delete_by
FROM t_sys_event_inbox_dlq WHERE delete_time IS NULL `

func inboxDlqScan(r *model.SysEventInboxDlq) []any {
	return []any{
		&r.ID, &r.ServiceName, &r.EventID, &r.Topic, &r.Payload,
		&r.ErrorMsg, &r.Revision, &r.RetryCount, &r.RetryLastTime, &r.RetryAfterTime,
		&r.CreateTime, &r.CreateBy, &r.UpdateTime, &r.UpdateBy, &r.DeleteTime, &r.DeleteBy,
	}
}

const outboxInsert = `INSERT INTO t_sys_event_outbox (
    id, service_name, event_id, topic, payload, status, fetch_token, fetch_time, sent_time,
    create_time, create_by, update_time, update_by, delete_time, delete_by
) VALUES `
const outboxTuple = "(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"

func outboxArgs(r *model.SysEventOutbox) []any {
	now := time.Now()
	if r.CreateTime.IsZero() {
		r.CreateTime = now
	}
	if r.UpdateTime.IsZero() {
		r.UpdateTime = now
	}
	if r.Status == "" {
		r.Status = model.OutboxStatusPending
	}
	return []any{
		r.ID, r.ServiceName, r.EventID, r.Topic, r.Payload,
		r.Status, r.FetchToken, r.FetchTime, r.SentTime,
		r.CreateTime, r.CreateBy, r.UpdateTime, r.UpdateBy, r.DeleteTime, r.DeleteBy,
	}
}

const outboxSelect = `SELECT id, service_name, event_id, topic, COALESCE(payload, ''), status, fetch_token, fetch_time, sent_time,
    create_time, create_by, update_time, update_by, delete_time, delete_by
FROM t_sys_event_outbox WHERE delete_time IS NULL `

func outboxScan(r *model.SysEventOutbox) []any {
	return []any{
		&r.ID, &r.ServiceName, &r.EventID, &r.Topic, &r.Payload,
		&r.Status, &r.FetchToken, &r.FetchTime, &r.SentTime,
		&r.CreateTime, &r.CreateBy, &r.UpdateTime, &r.UpdateBy, &r.DeleteTime, &r.DeleteBy,
	}
}

const outboxDlqInsert = `INSERT INTO t_sys_event_outbox_dlq (
    id, service_name, event_outbox_id, error_msg,
    retry_count, retry_last_time, retry_after_time,
    create_time, create_by, update_time, update_by, delete_time, delete_by
) VALUES `
const outboxDlqTuple = "(?,?,?,?,?,?,?,?,?,?,?,?,?)"

func outboxDlqArgs(r *model.SysEventOutboxDlq) []any {
	now := time.Now()
	if r.CreateTime.IsZero() {
		r.CreateTime = now
	}
	if r.UpdateTime.IsZero() {
		r.UpdateTime = now
	}
	return []any{
		r.ID, r.ServiceName, r.EventOutboxID, r.ErrorMsg, r.RetryCount,
		r.RetryLastTime, r.RetryAfterTime,
		r.CreateTime, r.CreateBy, r.UpdateTime, r.UpdateBy, r.DeleteTime, r.DeleteBy,
	}
}

const outboxDlqSelect = `SELECT id, service_name, event_outbox_id, COALESCE(error_msg, ''),
    retry_count, retry_last_time, retry_after_time,
    create_time, create_by, update_time, update_by, delete_time, delete_by
FROM t_sys_event_outbox_dlq WHERE delete_time IS NULL `

func outboxDlqScan(r *model.SysEventOutboxDlq) []any {
	return []any{
		&r.ID, &r.ServiceName, &r.EventOutboxID, &r.ErrorMsg, &r.RetryCount,
		&r.RetryLastTime, &r.RetryAfterTime,
		&r.CreateTime, &r.CreateBy, &r.UpdateTime, &r.UpdateBy, &r.DeleteTime, &r.DeleteBy,
	}
}
