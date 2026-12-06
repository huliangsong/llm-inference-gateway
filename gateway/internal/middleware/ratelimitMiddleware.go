package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"gateway/pkg/ctxkey"
	"gateway/pkg/ratelimit"

	"github.com/zeromicro/go-zero/rest/httpx"
)

// RateLimitMiddleware 多级限流中间件
// 第一级：API 全局限流（按 QPS）
// 第二级：用户级限流（按每分钟请求数）
// 第三级：模型级限流（高成本模型额外限制）
type RateLimitMiddleware struct {
	limiter       *ratelimit.Limiter
	apiPerSecond  int             //整个系统（全局 API 维度）”的总请求量上限。
	userPerMinute int             // 用于保障多租户的公平性，防止单个用户过度占用资源
	premiumPerMin int             //单个用户每分钟对“高成本模型”最多能请求多少次。
	premiumModels map[string]bool // 高成本模型名单
}

// NewRateLimitMiddleware 创建限流中间件
func NewRateLimitMiddleware(
	limiter *ratelimit.Limiter,
	apiPerSecond, userPerMinute, premiumPerMin int,
	premiumModels []string,
) *RateLimitMiddleware {
	pm := make(map[string]bool)
	for _, m := range premiumModels {
		pm[m] = true
	}
	return &RateLimitMiddleware{
		limiter:       limiter,
		apiPerSecond:  apiPerSecond,
		userPerMinute: userPerMinute,
		premiumPerMin: premiumPerMin,
		premiumModels: pm,
	}
}

// 串行过滤（漏斗模型） 只要有一关没过，直接 return 结束，连业务逻辑的门都进不去。
// Handle 限流检查
func (m *RateLimitMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		// 第一级：API 全局限流（每秒 N 次）
		allowed, err := m.limiter.Allow(ctx, "ratelimit:api:global", 1*time.Second, m.apiPerSecond)
		if err != nil || !allowed {
			httpx.ErrorCtx(ctx, w, &authError{msg: "请求过于频繁，请稍后重试", code: 429})
			return
		}

		// 第二级：用户级限流（每分钟 N 次）
		userID, _ := ctx.Value(ctxkey.UserID).(string)
		if userID != "" {
			allowed, _ := m.limiter.Allow(ctx, "ratelimit:user:"+userID, 1*time.Minute, m.userPerMinute)
			if !allowed {
				httpx.ErrorCtx(ctx, w, &authError{msg: "请求过于频繁，请稍后重试", code: 429})
				return
			}
		}

		// 第三级：模型级限流（高成本模型额外限制）
		modelName := extractModel(r)
		if modelName != "" && m.premiumModels[modelName] {
			key := "ratelimit:model:" + modelName
			if userID != "" {
				key = "ratelimit:model:" + modelName + ":user:" + userID
			}
			allowed, _ := m.limiter.Allow(ctx, key, 1*time.Minute, m.premiumPerMin)
			if !allowed {
				httpx.ErrorCtx(ctx, w, &authError{
					msg:  "高成本模型 " + modelName + " 请求过于频繁，请稍后重试",
					code: 429,
				})
				return
			}
		}

		next(w, r)
	}
}

// extractModel 从请求体中提取 model 字段
func extractModel(r *http.Request) string {
	if r.Body == nil {
		return ""
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		return ""
	}
	// 恢复 Body，让后续 handler 能正常读取
	r.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))

	var req struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(bodyBytes, &req) == nil {
		return req.Model
	}
	return ""
}
