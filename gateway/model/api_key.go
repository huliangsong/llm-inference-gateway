package model

import "time"

// APIKey API 密钥表（对应 api_keys 表）
type APIKey struct {
	ID           uint       `gorm:"primaryKey"`                                    // id
	UserID       uint       `gorm:"column:user_id;index;not null"`                 // user_id
	KeyValue     string     `gorm:"column:key_value;size:64;uniqueIndex;not null"` // key_value (SHA256)  API Key 的哈希值
	Name         string     `gorm:"column:name;size:100;default:default"`          // name
	Status       string     `gorm:"column:status;size:20;default:active"`          // status: active | revoked 可用和不可用
	MonthlyLimit int64      `gorm:"column:monthly_limit;default:1000000"`          // monthly_limit (Token限额)
	UsedTokens   int64      `gorm:"column:used_tokens;default:0"`                  // used_tokens  消耗的 Token 数量
	CreatedAt    time.Time  `gorm:"column:created_at"`                             // created_at
	ExpiresAt    *time.Time `gorm:"column:expires_at"`                             // expires_at (可为空)
}

func (APIKey) TableName() string { return "api_keys" }
