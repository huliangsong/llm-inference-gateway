package model

import (
	"database/sql/driver"
	"encoding/json"
	"time"
)

// JSON 类型：GORM 不原生支持 MySQL JSON 列，需要实现 Scan/Value 接口
type JSON json.RawMessage

func (j *JSON) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	bytes, ok := value.([]byte)
	if !ok {
		return nil
	}
	result := make(JSON, len(bytes))
	copy(result, bytes)
	*j = result
	return nil
}

func (j JSON) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, nil
	}
	return []byte(j), nil
}

// AsyncTask 异步任务表（对应 async_tasks 表）
type AsyncTask struct {
	ID          uint       `gorm:"primaryKey"`                                 // id
	TaskID      string     `gorm:"column:task_id;size:36;uniqueIndex;not null"` // task_id
	UserID      uint       `gorm:"column:user_id;index;not null"`              // user_id
	Model       string     `gorm:"column:model;size:50;not null"`              // model
	Status      string     `gorm:"column:status;size:20;default:pending"`      // status: pending | running | completed | failed
	Request     JSON       `gorm:"column:request;type:json;not null"`          // request (JSON)
	Result      *JSON      `gorm:"column:result;type:json"`                    // result (JSON, 可为空)
	ErrorMsg    *string    `gorm:"column:error_msg;type:text"`                 // error_msg
	RetryCount  uint8      `gorm:"column:retry_count;default:0"`               // retry_count
	CreatedAt   time.Time  `gorm:"column:created_at"`                          // created_at
	UpdatedAt   time.Time  `gorm:"column:updated_at"`                          // updated_at
	CompletedAt *time.Time `gorm:"column:completed_at"`                        // completed_at
}

func (AsyncTask) TableName() string { return "async_tasks" }