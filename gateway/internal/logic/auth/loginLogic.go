package auth

import (
	"context"
	"fmt"

	"gateway/internal/svc"
	"gateway/internal/types"
	"gateway/model"
	jwtutil "gateway/pkg/jwt"

	"github.com/zeromicro/go-zero/core/logx"
	"golang.org/x/crypto/bcrypt"
)

type LoginLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewLoginLogic(ctx context.Context, svcCtx *svc.ServiceContext) *LoginLogic {
	return &LoginLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *LoginLogic) Login(req *types.LoginRequest) (*types.AuthResponse, error) {
	// 1. 参数校验
	if req.Email == "" || req.Password == "" {
		return nil, fmt.Errorf("邮箱和密码不能为空")
	}

	// 2. 查用户
	var user model.User
	if err := l.svcCtx.DB.Where("email = ?", req.Email).First(&user).Error; err != nil {
		return nil, fmt.Errorf("邮箱或密码错误")
	}

	// 3. 检查账号状态
	if user.Status != "active" {
		return nil, fmt.Errorf("账号已被禁用")
	}

	// 4. bcrypt 密码比对
	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)); err != nil {
		return nil, fmt.Errorf("邮箱或密码错误")
	}

	// 5. 生成 JWT
	token, expiresAt, err := jwtutil.Generate(
		l.svcCtx.Config.JWT.Secret,
		l.svcCtx.Config.JWT.Expire,
		user.ID,
		user.Role,
	)
	if err != nil {
		return nil, err
	}

	l.Infof("用户登录成功: %s (id=%d, role=%s)", req.Email, user.ID, user.Role)
	return &types.AuthResponse{
		Token:     token,
		ExpiresAt: expiresAt,
		UserID:    int64(user.ID),
		Role:      user.Role,
	}, nil
}