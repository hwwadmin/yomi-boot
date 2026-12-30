// Package idempotency 定义 t_sys_biz 幂等表模型
//
// @author zwei
package idempotency

import (
	"time"
)

// 处理状态
const (
	StatusProcessing int8 = 1 // 处理中
	StatusCompleted  int8 = 2 // 已完成
)

// SysBiz 映射 t_sys_biz 幂等表
type SysBiz struct {
	ID            int64      `db:"id" json:"id,string"`                     // ID 是主键
	BizID         string     `db:"biz_id"`                                  // BizID 是业务幂等键
	BizSubID      string     `db:"biz_sub_id"`                              // BizSubID 是业务子幂等键
	OperationType string     `db:"operation_type"`                          // OperationType 是操作类型
	Status        int8       `db:"status"`                                  // Status 是处理状态：1-处理中，2-已完成
	ResponseData  []byte     `db:"response_data"`                           // ResponseData 是响应数据快照
	CreateTime    time.Time  `db:"create_time" json:"createTime"`           // CreateTime 是创建时间
	CreateBy      *int64     `db:"create_by" json:"createBy,omitempty"`     // CreateBy 是创建人
	UpdateTime    time.Time  `db:"update_time" json:"updateTime"`           // UpdateTime 是更新时间
	UpdateBy      *int64     `db:"update_by" json:"updateBy,omitempty"`     // UpdateBy 是更新人
	DeleteTime    *time.Time `db:"delete_time" json:"deleteTime,omitempty"` // DeleteTime 是软删除时间
	DeleteBy      *int64     `db:"delete_by" json:"deleteBy,omitempty"`     // DeleteBy 是删除人
}

// TableName 返回 t_sys_biz 幂等表名
func (SysBiz) TableName() string {
	return "t_sys_biz"
}
