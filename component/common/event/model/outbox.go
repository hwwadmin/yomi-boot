// Package model 定义消息队列事件持久化模型
//
// @author zwei
package model

import (
	"time"
)

// SysEventOutbox 映射 t_sys_event_outbox 发件箱表
type SysEventOutbox struct {
	ID          int64        `db:"id" json:"id,string"` // ID 是主键
	ServiceName string       `db:"service_name"`        // ServiceName 是发布方服务名
	EventID     string       `db:"event_id"`            // EventID 是全局唯一事件 ID
	Topic       string       `db:"topic"`               // Topic 是事件主题
	Payload     string       `db:"payload"`             // Payload 是事件负载
	Status      OutboxStatus `db:"status"`
	FetchToken  string       `db:"fetch_token" json:"-"` // 每轮认领的唯一标识
	FetchTime   *time.Time   `db:"fetch_time"`
	SentTime    *time.Time   `db:"sent_time"`
	CreateTime  time.Time    `db:"create_time" json:"createTime"`           // CreateTime 是创建时间
	CreateBy    *int64       `db:"create_by" json:"createBy,omitempty"`     // CreateBy 是创建人
	UpdateTime  time.Time    `db:"update_time" json:"updateTime"`           // UpdateTime 是更新时间
	UpdateBy    *int64       `db:"update_by" json:"updateBy,omitempty"`     // UpdateBy 是更新人
	DeleteTime  *time.Time   `db:"delete_time" json:"deleteTime,omitempty"` // DeleteTime 是软删除时间
	DeleteBy    *int64       `db:"delete_by" json:"deleteBy,omitempty"`     // DeleteBy 是删除人
}

// TableName 返回发件箱表名
func (SysEventOutbox) TableName() string {
	return "t_sys_event_outbox"
}
