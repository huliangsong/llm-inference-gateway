package config

import "github.com/zeromicro/go-zero/rest"

// ============================================================================
// Config — 顶层配置, conf.MustLoad("etc/gateway.yaml", &c) 加载
// ============================================================================

type Config struct {
	rest.RestConf          `yaml:",inline"`   // go-zero 内嵌: Name/Host/Port/Mode...
	Database       DatabaseConfig            `yaml:"Database"`
	Redis          RedisConfig               `yaml:"Redis"`
	JWT            JWTConfig                 `yaml:"JWT"`
	RateLimit      RateLimitConfig           `yaml:"RateLimit"`
	CircuitBreaker CircuitBreakerConfig      `yaml:"CircuitBreaker"`
	GRPC           GRPCConfig                `yaml:"GRPC"`
	Providers      []ProviderConfig          `yaml:"Providers"`
	Pipeline       PipelineConfig            `yaml:"Pipeline"`
	AsyncTask      AsyncTaskConfig           `yaml:"AsyncTask"`
	Observability  ObservabilityConfig       `yaml:"Observability"`
}

// ---- 数据库 ----

type DatabaseConfig struct {
	Driver          string `yaml:"Driver"`
	DSN             string `yaml:"DSN"`
	MaxOpenConns    int    `yaml:"MaxOpenConns"`
	MaxIdleConns    int    `yaml:"MaxIdleConns"`
	ConnMaxLifetime int    `yaml:"ConnMaxLifetime"` // 秒
}

// ---- Redis ----

type RedisConfig struct {
	Addr     string `yaml:"Addr"`
	Password string `yaml:"Password"`
	DB       int    `yaml:"DB"`
}

// ---- JWT ----

type JWTConfig struct {
	Secret        string `yaml:"Secret"`
	Expire        int64  `yaml:"Expire"`        // Access Token 有效期 (秒)
	RefreshExpire int64  `yaml:"RefreshExpire"` // Refresh Token 有效期 (秒)
}

// ---- 限流 ----

type RateLimitConfig struct {
	UserPerMinute  int `yaml:"UserPerMinute"`  // 每用户每分钟
	APIPerSecond   int `yaml:"APIPerSecond"`   // 全局限流 QPS
	PremiumPerMinute int `yaml:"PremiumPerMinute"` // 高成本模型限制
}

// ---- 熔断 ----

type CircuitBreakerConfig struct {
	FailureThreshold int `yaml:"FailureThreshold"` // 连续 N 次失败触发熔断
	Timeout          int `yaml:"Timeout"`           // 熔断持续时间 (秒)
	HalfOpenMaxReqs  int `yaml:"HalfOpenMaxReqs"`   // 半开试探请求数
}

// ---- gRPC ----

type GRPCConfig struct {
	AgentAddr  string `yaml:"AgentAddr"`  // Python Agent 地址
	Timeout    int    `yaml:"Timeout"`    // 连接超时 (秒)
	MaxRetries int    `yaml:"MaxRetries"` // 重试次数
}

// ---- Provider / Model ----

// ProviderConfig LLM 供应商配置
type ProviderConfig struct {
	Name       string        `yaml:"name"`
	BaseURL    string        `yaml:"base_url"`
	APIKey     string        `yaml:"api_key"`
	Models     []ModelConfig `yaml:"models"`
	Timeout    int           `yaml:"timeout"`     // HTTP 超时 (秒)
	MaxRetries int           `yaml:"max_retries"` // HTTP 调用重试
}

// ModelConfig 单个模型完整元数据 — 全部来自 yaml, 零硬编码
//
// 面试金句:
//   "每个模型不只是名字和价格, 我还配了 retry_model 字段形成一条升级链。
//    运维要调整重试策略？改 yaml 就行，不用动代码。"
type ModelConfig struct {
	Name            string  `yaml:"name"`             // 模型名, 如 "gpt-4o"
	Tier            string  `yaml:"tier"`             // premium / standard / budget
	PromptPrice     float64 `yaml:"prompt_price"`     // 输入价格 $/1K tokens
	CompletionPrice float64 `yaml:"completion_price"` // 输出价格 $/1K tokens
	MaxTokens       int     `yaml:"max_tokens"`       // 最大上下文长度
	RetryModel      string  `yaml:"retry_model"`      // 质量不合格时升级到哪个模型 (空=不重试)
	MaxRetries      int     `yaml:"max_retries"`      // 单次请求最大重试次数
}

// ---- 请求处理流水线 ----

// PipelineConfig 请求处理流水线配置
type PipelineConfig struct {
	Cache    CachePipelineConfig    `yaml:"Cache"`
	Route    RoutePipelineConfig    `yaml:"Route"`
	Evaluate EvaluatePipelineConfig `yaml:"Evaluate"`
}

// CachePipelineConfig 语义缓存配置
type CachePipelineConfig struct {
	Enabled              bool   `yaml:"enabled"`
	SimilarityThreshold  float64 `yaml:"similarity_threshold"` // ≥此值直接返回 (默认 0.92)
	VerifyThreshold      float64 `yaml:"verify_threshold"`     // ≥此值进入二次确认 (默认 0.85)
	TTL                  string  `yaml:"ttl"`                   // 缓存有效期
}

// RoutePipelineConfig 智能路由配置
type RoutePipelineConfig struct {
	Enabled bool `yaml:"enabled"`
	Timeout int  `yaml:"timeout"` // 调用超时 (秒)
}

// EvaluatePipelineConfig 质量评估配置
//
// 面试金句:
//   "评估阈值不是硬编码的 70/30，是 yaml 配置的。不同业务线可以配不同阈值——
//    客服场景可以降到 60 分（容忍度更高），合同审查场景可以提到 85 分（要严格）。"
type EvaluatePipelineConfig struct {
	Enabled         bool    `yaml:"enabled"`
	PassThreshold   float64 `yaml:"pass_threshold"` // ≥此分通过
	RejectThreshold float64 `yaml:"reject_threshold"` // <此分拒绝
	Timeout         int     `yaml:"timeout"`          // 评估超时 (秒)
	EvalModel       string  `yaml:"eval_model"`       // 评估用轻量模型
}

// ---- 异步任务 ----

type AsyncTaskConfig struct {
	MaxRetries   int `yaml:"MaxRetries"`
	RetryBackoff int `yaml:"RetryBackoff"` // 重试间隔 (秒)
	TaskTimeout  int `yaml:"TaskTimeout"`  // 任务超时 (秒)
}

// ---- 可观测 ----

type ObservabilityConfig struct {
	Prometheus PromConfig `yaml:"Prometheus"`
	Tracing    TraceConfig `yaml:"Tracing"`
}

type PromConfig struct {
	Enabled bool `yaml:"Enabled"`
	Port    int  `yaml:"Port"`
}

type TraceConfig struct {
	Enabled  bool    `yaml:"Enabled"`
	Endpoint string  `yaml:"Endpoint"`
	Sampler  float64 `yaml:"Sampler"`
}