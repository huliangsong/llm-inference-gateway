// Package ctxkey 定义 context 中传递的 key，避免字符串冲突
package ctxkey

// contextKey 私有类型，防止包外直接用字符串作为 key
type contextKey string

const (
	// UserID 用户 ID（从 JWT 解析后注入 context）
	UserID contextKey = "user_id"
	// UserRole 用户角色（user | admin）
	UserRole contextKey = "user_role"
)