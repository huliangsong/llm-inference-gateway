package admin

import (
	"context"
	"time"

	"gateway/internal/svc"
	"gateway/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

var startTime = time.Now()

type HealthLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewHealthLogic(ctx context.Context, svcCtx *svc.ServiceContext) *HealthLogic {
	return &HealthLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *HealthLogic) Health() (*types.HealthResponse, error) {
	// 收集所有 Provider 的熔断状态
	providerStates := make(map[string]string)
	for name, state := range l.svcCtx.CircuitBreaker.AllStates() {
		providerStates[name] = state
	}

	return &types.HealthResponse{
		Status:    "ok",
		Version:   "1.0.0",
		Uptime:    int64(time.Since(startTime).Seconds()),
		Providers: providerStates,
	}, nil
}