// Package model 定义消息队列事件持久化模型
//
// @author zwei
package model

import (
	"time"
)

// SysEventInboxDlq 映射 t_sys_event_inbox_dlq 收件箱死信表
type SysEventInboxDlq struct {
	ID             int64      `db:"id" json:"id,string"`                     // ID 是主键
	ServiceName    string     `db:"service_name"`                            // ServiceName 是消费方服务名
	EventID        string     `db:"event_id"`                                // EventID 是全局唯一事件 ID
	Topic          string     `db:"topic"`                                   // Topic 是事件主题
	Payload        string     `db:"payload"`                                 // Payload 是事件负载
	ErrorMsg       string     `db:"error_msg"`                               // ErrorMsg 是失败信息
	Revision       int64      `db:"revision"`                                // 同一事件再次转入死信时递增，防止旧重投清理新失败
	RetryCount     int        `db:"retry_count"`                             // RetryCount 是已重试次数
	RetryLastTime  *time.Time `db:"retry_last_time"`                         // RetryLastTime 是最后重投时间
	RetryAfterTime *time.Time `db:"retry_after_time"`                        // RetryAfterTime 是最早可重投时间
	CreateTime     time.Time  `db:"create_time" json:"createTime"`           // CreateTime 是创建时间
	CreateBy       *int64     `db:"create_by" json:"createBy,omitempty"`     // CreateBy 是创建人
	UpdateTime     time.Time  `db:"update_time" json:"updateTime"`           // UpdateTime 是更新时间
	UpdateBy       *int64     `db:"update_by" json:"updateBy,omitempty"`     // UpdateBy 是更新人
	DeleteTime     *time.Time `db:"delete_time" json:"deleteTime,omitempty"` // DeleteTime 是软删除时间
	DeleteBy       *int64     `db:"delete_by" json:"deleteBy,omitempty"`     // DeleteBy 是删除人
}

// TableName 返回收件箱死信表名
func (SysEventInboxDlq) TableName() string {
	return "t_sys_event_inbox_dlq"
}
