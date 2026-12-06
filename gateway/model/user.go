// Package model 数据库 GORM 模型定义
// 一个文件对应一张表，struct 字段通过 gorm tag 映射到 MySQL 列
package model

import "time"

// User 用户表（对应 users 表）
// GORM 默认规则：User → users、ID → id、CreatedAt → created_at
type User struct {
	ID        uint      `gorm:"primaryKey"`                                // id
	Email     string    `gorm:"column:email;uniqueIndex;size:255;not null"` // email
	Password  string    `gorm:"column:password;size:255;not null"`          // password (bcrypt)
	Role      string    `gorm:"column:role;size:20;default:user"`           // role: user | admin
	Status    string    `gorm:"column:status;size:20;default:active"`       // status: active | disabled
	CreatedAt time.Time `gorm:"column:created_at"`                          // created_at
	UpdatedAt time.Time `gorm:"column:updated_at"`                          // updated_at
}

func (User) TableName() string { return "users" }