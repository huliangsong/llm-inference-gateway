package auth

import (
	"context"
	"fmt"
	"regexp"

	"gateway/internal/svc"
	"gateway/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type SendCodeLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSendCodeLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SendCodeLogic {
	return &SendCodeLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// SendCode 发送邮箱验证码
// 当前为 Mock 实现，开发环境固定返回成功
// TODO: 生产环境对接邮件服务（如 SendGrid/阿里云邮件推送）+ Redis 存储验证码
func (l *SendCodeLogic) SendCode(req *types.SendCodeRequest) (any, error) {
	// 1. 邮箱格式校验
	if req.Email == "" {
		return nil, fmt.Errorf("邮箱不能为空")
	}
	emailRegex := regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
	if !emailRegex.MatchString(req.Email) {
		return nil, fmt.Errorf("邮箱格式不正确")
	}

	// 2. 生成 6 位验证码
	code := "123456" // TODO: rand.Intn(900000) + 100000

	// 3. 存入 Redis（TODO: 模块 7 实现）
	// key := fmt.Sprintf("email_code:%s", req.Email)
	// l.svcCtx.Redis.Set(ctx, key, code, 5*time.Minute)

	// 4. 发送邮件（TODO: 生产环境对接）
	l.Infof("[Mock] 验证码已发送到 %s，验证码：%s", req.Email, code)

	return map[string]string{
		"message": "验证码已发送（开发环境：请查看日志获取验证码）",
	}, nil
}