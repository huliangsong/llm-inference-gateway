package model

import "time"

// AuditLog 审计日志表（对应 audit_logs 表）
type AuditLog struct {
	ID        uint      `gorm:"primaryKey"`                              // id
	UserID    *uint     `gorm:"column:user_id;index"`                    // user_id (可为空)
	Action    string    `gorm:"column:action;size:50;index;not null"`    // action: chat | create_key | login | register
	Detail    *JSON     `gorm:"column:detail;type:json"`                 // detail (JSON)
	IP        *string   `gorm:"column:ip;size:45"`                       // ip
	UserAgent *string   `gorm:"column:user_agent;size:500"`              // user_agent
	CreatedAt time.Time `gorm:"column:created_at;index"`                 // created_at
}

func (AuditLog) TableName() string { return "audit_logs" }