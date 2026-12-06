package admin

import (
	"context"

	"gateway/internal/svc"
	"gateway/internal/types"
	"gateway/pkg/pricing"

	"github.com/zeromicro/go-zero/core/logx"
)

type ModelsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewModelsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ModelsLogic {
	return &ModelsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ModelsLogic) Models() (*types.ModelsResponse, error) {
	allModels := pricing.AllModels()
	result := make([]types.ModelInfo, 0, len(allModels))

	for _, m := range allModels {
		id := m.ID
		// 查找该模型对应的 Provider
		providerName := "unknown"
		for _, pc := range l.svcCtx.Config.Providers {
			for _, model := range pc.Models {
				if model.Name == id {
					providerName = pc.Name
					break
				}
			}
		}

		// 获取熔断状态
		status := l.svcCtx.CircuitBreaker.AllStates()[providerName]
		if status == "" {
			status = "closed"
		}

		result = append(result, types.ModelInfo{
			ID:       id,
			Provider: providerName,
			Cost:     m.AvgPrice,
			Status:   status,
		})
	}

	return &types.ModelsResponse{Models: result}, nil
}