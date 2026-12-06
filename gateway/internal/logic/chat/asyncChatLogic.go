// Code scaffolded by goctl. Safe to edit.
// goctl 1.9.2

package chat

import (
	"context"

	"gateway/internal/svc"
	"gateway/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type AsyncChatLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewAsyncChatLogic(ctx context.Context, svcCtx *svc.ServiceContext) *AsyncChatLogic {
	return &AsyncChatLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *AsyncChatLogic) AsyncChat(req *types.ChatRequest) (resp *types.AsyncTaskResponse, err error) {
	// todo: add your logic here and delete this line

	return
}
