package svc

import (
	"context"
	"fmt"
	"time"

	"gateway/grpcclient"
	"gateway/internal/config"
	"gateway/internal/middleware"
	"gateway/model"
	"gateway/pkg/circuitbreaker"
	"gateway/pkg/pricing"
	"gateway/pkg/ratelimit"
	"gateway/provider"

	"github.com/redis/go-redis/v9"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/rest"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type ServiceContext struct {
	Config           config.Config
	DB               *gorm.DB
	Redis            *redis.Client
	ProviderRegistry *provider.Registry
	CircuitBreaker   *circuitbreaker.Manager
	GRPCClient       *grpcclient.Client
	Auth             rest.Middleware
	Admin            rest.Middleware
	RateLimit        rest.Middleware
}

func NewServiceContext(c config.Config) *ServiceContext {
	db, err := initDB(c)
	if err != nil {
		panic(fmt.Sprintf("MySQL 连接失败: %v", err))
	}
	if c.Mode == "dev" {
		if err := db.AutoMigrate(
			&model.User{}, &model.APIKey{}, &model.TokenUsage{},
			&model.AsyncTask{}, &model.AuditLog{},
		); err != nil {
			panic(fmt.Sprintf("数据库迁移失败: %v", err))
		}
		logx.Info("数据库表自动迁移完成")
	}

	rdb := initRedis(c)

	cbMgr := circuitbreaker.NewManager(circuitbreaker.Config{
		FailureThreshold: c.CircuitBreaker.FailureThreshold,
		Timeout:          time.Duration(c.CircuitBreaker.Timeout) * time.Second,
		HalfOpenMaxReqs:  c.CircuitBreaker.HalfOpenMaxReqs,
	})

	limiter := ratelimit.NewLimiter(rdb)

	// 从 yaml 配置中提取 premium 模型列表（不再硬编码）
	var premiumModels []string
	for _, pc := range c.Providers {
		for _, m := range pc.Models {
			if m.Tier == "premium" {
				premiumModels = append(premiumModels, m.Name)
			}
		}
	}
	premiumPerMin := c.RateLimit.PremiumPerMinute
	if premiumPerMin <= 0 {
		premiumPerMin = 5 // 兜底默认值
	}

	//grpc的连接，c.GRPC.AgentAddr（包含ip和端口的字符串）
	grpcClient, err := grpcclient.New(c.GRPC.AgentAddr, time.Duration(c.GRPC.Timeout)*time.Second)
	if err != nil {
		logx.Errorf("gRPC 连接失败: %v（智能路由/缓存/评估功能不可用）", err)
	}

	// 初始化定价索引 (从 yaml 配置构建, 降级链/重试升级链/模型广场 全依赖这个)
	pricing.Init(c.Providers)
	logx.Infof("模型定价索引已加载 (%d 个模型)", len(c.Providers))

	return &ServiceContext{
		Config:           c,
		DB:               db,
		Redis:            rdb,
		CircuitBreaker:   cbMgr,
		GRPCClient:       grpcClient,
		ProviderRegistry: provider.NewRegistry(c.Providers),
		Auth:             middleware.NewAuthMiddleware(c.JWT.Secret).Handle,
		Admin:            middleware.NewAdminMiddleware().Handle,
		RateLimit: middleware.NewRateLimitMiddleware(
			limiter,
			c.RateLimit.APIPerSecond,
			c.RateLimit.UserPerMinute,
			premiumPerMin,
			premiumModels,
		).Handle,
	}
}

func initDB(c config.Config) (*gorm.DB, error) {
	dbCfg := c.Database
	if dbCfg.DSN == "" {
		return nil, fmt.Errorf("数据库 DSN 未配置")
	}
	gormCfg := &gorm.Config{
		Logger:                 logger.Default.LogMode(logger.Info),
		SkipDefaultTransaction: true,
		PrepareStmt:            true,
	}
	db, err := gorm.Open(mysql.Open(dbCfg.DSN), gormCfg)
	if err != nil {
		return nil, fmt.Errorf("gorm.Open 失败: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("获取 sql.DB 失败: %w", err)
	}
	sqlDB.SetMaxOpenConns(dbCfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(dbCfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(time.Duration(dbCfg.ConnMaxLifetime) * time.Second)
	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("MySQL Ping 失败: %w", err)
	}
	logx.Infof("MySQL 已连接: MaxOpenConns=%d MaxIdleConns=%d", dbCfg.MaxOpenConns, dbCfg.MaxIdleConns)
	return db, nil
}

func initRedis(c config.Config) *redis.Client {
	rdb := redis.NewClient(&redis.Options{Addr: c.Redis.Addr, Password: c.Redis.Password, DB: c.Redis.DB})
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		logx.Errorf("Redis 连接失败: %v（限流/缓存功能不可用）", err)
	} else {
		logx.Info("Redis 已连接")
	}
	return rdb
}
