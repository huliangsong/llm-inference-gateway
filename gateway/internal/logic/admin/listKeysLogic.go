package admin

import (
	"context"
	"strconv"

	"gateway/internal/svc"
	"gateway/internal/types"
	"gateway/model"
	"gateway/pkg/ctxkey"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListKeysLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListKeysLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListKeysLogic {
	return &ListKeysLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListKeysLogic) ListKeys() ([]types.KeyResponse, error) {
	userIDStr, _ := l.ctx.Value(ctxkey.UserID).(string)
	userID, _ := strconv.ParseUint(userIDStr, 10, 64)

	var keys []model.APIKey
	if err := l.svcCtx.DB.Where("user_id = ?", userID).Find(&keys).Error; err != nil {
		return nil, &bizErr{msg: "查询失败", code: 500}
	}

	result := make([]types.KeyResponse, len(keys))
	for i, k := range keys {
		result[i] = types.KeyResponse{
			ID:        int64(k.ID),
			Key:       maskKey(k.KeyValue),
			Name:      k.Name,
			Status:    k.Status,
			CreatedAt: k.CreatedAt.Unix(),
		}
	}
	return result, nil
}

// maskKey 脱敏展示 Key（只显示前 8 位 + 后 4 位）
func maskKey(key string) string {
	if len(key) <= 12 {
		return key[:4] + "****"
	}
	return key[:8] + "****" + key[len(key)-4:]
}