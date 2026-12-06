package middleware

import (
	"net/http"

	"gateway/pkg/ctxkey"

	"github.com/zeromicro/go-zero/rest/httpx"
)

// AdminMiddleware RBAC 权限中间件：只允许 admin 角色访问
// 必须在 Auth 中间件之后执行（依赖 context 中的 user_role）
type AdminMiddleware struct{}

func NewAdminMiddleware() *AdminMiddleware {
	return &AdminMiddleware{}
}

func (m *AdminMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		role, _ := r.Context().Value(ctxkey.UserRole).(string)
		if role != "admin" {
			httpx.ErrorCtx(r.Context(), w, &authError{
				msg:  "权限不足，仅管理员可访问",
				code: 403,
			})
			return
		}
		next(w, r)
	}
}