package middleware

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"gateway/pkg/ctxkey"
	jwtutil "gateway/pkg/jwt"

	"github.com/zeromicro/go-zero/rest/httpx"
)

// AuthMiddleware JWT 鉴权中间件
type AuthMiddleware struct {
	secret string
}

// NewAuthMiddleware 创建鉴权中间件
func NewAuthMiddleware(jwtSecret string) *AuthMiddleware {
	return &AuthMiddleware{secret: jwtSecret}
}

// Handle 中间件处理函数
// 从 Authorization header 提取 Bearer Token → 解析 JWT → 注入 user_id/role 到 context
func (m *AuthMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 1. 提取 Token
		tokenStr := extractToken(r)
		if tokenStr == "" {
			httpx.ErrorCtx(r.Context(), w, &authError{msg: "未提供认证 Token", code: 401})
			return
		}

		// 2. 解析 JWT
		claims, err := jwtutil.Parse(m.secret, tokenStr)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, &authError{msg: "Token 无效或已过期", code: 401})
			return
		}

		// 3. 注入用户信息到 context
		ctx := r.Context()
		ctx = context.WithValue(ctx, ctxkey.UserID, strconv.FormatUint(uint64(claims.UserID), 10))
		ctx = context.WithValue(ctx, ctxkey.UserRole, claims.Role)

		next(w, r.WithContext(ctx))
	}
}

// extractToken 从请求头提取 Bearer Token
func extractToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return ""
	}
	parts := strings.SplitN(auth, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

// authError 自定义鉴权错误，实现 go-zero httpx 的错误接口
type authError struct {
	msg  string
	code int
}

func (e *authError) Error() string { return e.msg }
func (e *authError) Code() int     { return e.code }