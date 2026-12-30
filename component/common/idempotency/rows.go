package idempotency

import "time"

const bizInsert = `INSERT INTO t_sys_biz (
    id, biz_id, biz_sub_id, operation_type, status, response_data,
    create_time, create_by, update_time, update_by, delete_time, delete_by
) VALUES `
const bizTuple = "(?,?,?,?,?,?,?,?,?,?,?,?)"

func bizArgs(r *SysBiz) []any {
	now := time.Now()
	if r.CreateTime.IsZero() {
		r.CreateTime = now
	}
	if r.UpdateTime.IsZero() {
		r.UpdateTime = now
	}
	if r.Status == 0 {
		r.Status = StatusProcessing
	}
	return []any{
		r.ID, r.BizID, r.BizSubID, r.OperationType, r.Status,
		r.ResponseData,
		r.CreateTime, r.CreateBy, r.UpdateTime, r.UpdateBy, r.DeleteTime, r.DeleteBy,
	}
}

const bizSelect = `SELECT id, biz_id, biz_sub_id, operation_type, status, response_data,
    create_time, create_by, update_time, update_by, delete_time, delete_by
FROM t_sys_biz WHERE delete_time IS NULL `

func bizScan(r *SysBiz) []any {
	return []any{
		&r.ID, &r.BizID, &r.BizSubID, &r.OperationType, &r.Status,
		&r.ResponseData,
		&r.CreateTime, &r.CreateBy, &r.UpdateTime, &r.UpdateBy, &r.DeleteTime, &r.DeleteBy,
	}
}
