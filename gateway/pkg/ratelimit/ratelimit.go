// Package ratelimit 基于 Redis 滑动窗口的分布式限流器
package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// ========== Lua 脚本：滑动窗口原子操作 ==========
// KEYS[1] = Redis key
// ARGV[1] = 窗口大小（秒）
// ARGV[2] = 窗口内最大请求数
// ARGV[3] = 当前时间戳（微秒，确保唯一性）
// 返回：1 = 允许，0 = 拒绝
const slidingWindowScript = `
local key       = KEYS[1]
local window    = tonumber(ARGV[1])
local limit     = tonumber(ARGV[2])
local now       = tonumber(ARGV[3])
local threshold = now - window * 1000000

-- 1. 删除窗口外的过期请求
redis.call("ZREMRANGEBYSCORE", key, 0, threshold)

-- 2. 统计当前窗口内的请求数
local count = redis.call("ZCARD", key)
if count >= limit then
    return 0  -- 被限流
end

-- 3. 记录当前请求
redis.call("ZADD", key, now, now)
-- 4. 设置 key 过期时间（窗口大小 + 1 秒缓冲区）
redis.call("EXPIRE", key, window + 1)

return 1  -- 放行
`

// Limiter 滑动窗口限流器
type Limiter struct {
	rdb    *redis.Client
	script *redis.Script
}

// NewLimiter 创建限流器
func NewLimiter(rdb *redis.Client) *Limiter {
	return &Limiter{
		rdb:    rdb,
		script: redis.NewScript(slidingWindowScript),
	}
}

// Allow 检查请求是否被允许
// key: 限流键（如 "ratelimit:user:123"）
// window: 窗口大小
// limit: 窗口内最大请求数
// 返回 true 表示放行，false 表示被限流
func (l *Limiter) Allow(ctx context.Context, key string, window time.Duration, limit int) (bool, error) {
	if limit <= 0 {
		return true, nil // 不限流
	}

	now := time.Now().UnixMicro()

	result, err := l.script.Run(ctx, l.rdb, []string{key},
		int(window.Seconds()),
		limit,
		now,
	).Int()

	if err != nil {
		return false, fmt.Errorf("限流 Lua 脚本执行失败: %w", err)
	}

	return result == 1, nil
}