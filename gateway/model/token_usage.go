package model

import "time"

// TokenUsage Token 消耗明细表（对应 token_usage 表）
type TokenUsage struct {
	ID               uint      `gorm:"primaryKey"`                                   // id
	UserID           uint      `gorm:"column:user_id;index;not null"`                // user_id
	APIKeyID         uint      `gorm:"column:api_key_id;index;not null"`             // api_key_id
	Model            string    `gorm:"column:model;size:50;index;not null"`          // model
	PromptTokens     int       `gorm:"column:prompt_tokens;default:0"`               // prompt_tokens
	CompletionTokens int       `gorm:"column:completion_tokens;default:0"`           // completion_tokens
	TotalTokens      int       `gorm:"column:total_tokens;default:0"`                // total_tokens
	Cost             float64   `gorm:"column:cost;type:decimal(10,6);default:0"`     // cost (USD)
	Cached           bool      `gorm:"column:cached;default:false"`                  // cached
	LatencyMs        int       `gorm:"column:latency_ms;default:0"`                  // latency_ms
	Status           string    `gorm:"column:status;size:20;default:success"`        // status: success | error
	ErrorMsg         *string   `gorm:"column:error_msg;type:text"`                   // error_msg
	RequestID        string    `gorm:"column:request_id;size:36;index;not null"`     // request_id
	CreatedAt        time.Time `gorm:"column:created_at;index"`                      // created_at
}

func (TokenUsage) TableName() string { return "token_usage" }