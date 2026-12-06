package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"

	"gateway/internal/svc"
	"gateway/internal/types"
	"gateway/model"
	"gateway/pkg/ctxkey"

	"github.com/zeromicro/go-zero/core/logx"
)

type CreateKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateKeyLogic {
	return &CreateKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *CreateKeyLogic) CreateKey(req *types.CreateKeyRequest) (*types.KeyResponse, error) {
	// 从 context 获取当前用户
	userIDStr, _ := l.ctx.Value(ctxkey.UserID).(string)
	userID, _ := strconv.ParseUint(userIDStr, 10, 64)

	// 生成 API Key（32 字节随机字符串）
	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		return nil, errInternal("生成 Key 失败")
	}
	keyValue := hex.EncodeToString(rawKey)

	// 写入数据库
	apiKey := model.APIKey{
		UserID:       uint(userID),
		KeyValue:     keyValue,
		Name:         req.Name,
		MonthlyLimit: req.MonthlyLimit,
		Status:       "active",
	}
	if err := l.svcCtx.DB.Create(&apiKey).Error; err != nil {
		return nil, errInternal("创建 API Key 失败")
	}

	l.Infof("API Key 创建: user=%d name=%s", userID, req.Name)

	return &types.KeyResponse{
		ID:        int64(apiKey.ID),
		Key:       keyValue,
		Name:      apiKey.Name,
		Status:    apiKey.Status,
		CreatedAt: apiKey.CreatedAt.Unix(),
	}, nil
}

func errInternal(msg string) error {
	return &bizErr{msg: msg, code: 500}
}

type bizErr struct {
	msg  string
	code int
}

func (e *bizErr) Error() string { return e.msg }
func (e *bizErr) Code() int     { return e.code }