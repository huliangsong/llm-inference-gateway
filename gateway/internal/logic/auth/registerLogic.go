package auth

import (
	"context"
	"fmt"
	"regexp"

	"gateway/internal/svc"
	"gateway/internal/types"
	"gateway/model"
	jwtutil "gateway/pkg/jwt"

	"github.com/zeromicro/go-zero/core/logx"
	"golang.org/x/crypto/bcrypt"
)

type RegisterLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRegisterLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RegisterLogic {
	return &RegisterLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *RegisterLogic) Register(req *types.RegisterRequest) (*types.AuthResponse, error) {
	// 1. 参数校验
	if err := validateRegister(req); err != nil {
		return nil, err
	}

	// 2. 验证码校验（TODO: 对接 Redis 验证码存储，当前开发环境跳过）
	// 生产环境：从 Redis 读取验证码比对，失败则拒绝

	// 3. 检查邮箱是否已注册
	var existUser model.User
	if err := l.svcCtx.DB.Where("email = ?", req.Email).First(&existUser).Error; err == nil {
		return nil, fmt.Errorf("该邮箱已注册")
	}

	// 4. bcrypt 加密密码
	hashedPwd, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("密码加密失败: %w", err)
	}

	// 5. 写入数据库
	user := model.User{
		Email:    req.Email,
		Password: string(hashedPwd),
		Role:     "user",
		Status:   "active",
	}
	if err := l.svcCtx.DB.Create(&user).Error; err != nil {
		return nil, fmt.Errorf("用户创建失败: %w", err)
	}

	// 6. 生成 JWT
	token, expiresAt, err := jwtutil.Generate(
		l.svcCtx.Config.JWT.Secret,
		l.svcCtx.Config.JWT.Expire,
		user.ID,
		user.Role,
	)
	if err != nil {
		return nil, err
	}

	l.Infof("用户注册成功: %s (id=%d)", req.Email, user.ID)
	return &types.AuthResponse{
		Token:     token,
		ExpiresAt: expiresAt,
		UserID:    int64(user.ID),
		Role:      user.Role,
	}, nil
}

func validateRegister(req *types.RegisterRequest) error {
	if req.Email == "" || req.Password == "" {
		return fmt.Errorf("邮箱和密码不能为空")
	}
	// 邮箱格式校验
	emailRegex := regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
	if !emailRegex.MatchString(req.Email) {
		return fmt.Errorf("邮箱格式不正确")
	}
	if len(req.Password) < 6 {
		return fmt.Errorf("密码至少 6 位")
	}
	return nil
}