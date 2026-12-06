package admin

import (
	"context"

	"gateway/internal/svc"
	"gateway/internal/types"
	"gateway/model"

	"github.com/zeromicro/go-zero/core/logx"
)

type StatsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewStatsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *StatsLogic {
	return &StatsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *StatsLogic) Stats() (*types.StatsResponse, error) {
	var stats types.StatsResponse

	// 总请求数
	l.svcCtx.DB.Model(&model.TokenUsage{}).Count(&stats.TotalRequests)

	// 总 Token
	l.svcCtx.DB.Model(&model.TokenUsage{}).
		Select("COALESCE(SUM(total_tokens), 0)").
		Scan(&stats.TotalTokens)

	// 总费用
	l.svcCtx.DB.Model(&model.TokenUsage{}).
		Select("COALESCE(SUM(cost), 0)").
		Scan(&stats.TotalCost)

	// 缓存命中率
	var cachedCount int64
	l.svcCtx.DB.Model(&model.TokenUsage{}).Where("cached = ?", true).Count(&cachedCount)
	if stats.TotalRequests > 0 {
		stats.CacheHitRate = float64(cachedCount) / float64(stats.TotalRequests) * 100
	}

	// 平均延迟
	l.svcCtx.DB.Model(&model.TokenUsage{}).
		Select("COALESCE(AVG(latency_ms), 0)").
		Scan(&stats.AvgLatency)

	return &stats, nil
}