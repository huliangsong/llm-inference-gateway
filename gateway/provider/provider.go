// Package provider LLM Provider 适配层
// 定义统一接口，各 Provider 实现该接口，支持灵活扩展
package provider

import (
	"context"
	"fmt"
	"sync"

	"gateway/internal/config"
)

// ========== 通用数据结构 ==========

// Message 消息结构（兼容 OpenAI 格式）
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest 聊天请求
type ChatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Stream      bool      `json:"stream,omitempty"`
	Temperature float64   `json:"temperature,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
}

// ChatResponse 聊天响应
type ChatResponse struct {
	ID               string `json:"id"`
	Object           string `json:"object"`
	Model            string `json:"model"`
	Content          string `json:"content"`
	FinishReason     string `json:"finish_reason"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	TotalTokens      int    `json:"total_tokens"`
}

// StreamChunk 流式响应块
type StreamChunk struct {
	Content string `json:"content"`
	Done    bool   `json:"done"`
	Error   error  `json:"-"`
}

// ========== Provider 接口 ==========

// Provider LLM Provider 统一接口
// 每种模型供应商实现这个接口，网关通过接口调用，不关心底层是哪个供应商
type Provider interface {
	// Name 返回 Provider 名称（openai / deepseek / zhipu）
	Name() string

	// Models 返回该 Provider 支持的模型列表
	Models() []string

	// Chat 同步对话（非流式）
	Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error)

	// ChatStream 流式对话，返回 channel 逐块推送
	ChatStream(ctx context.Context, req *ChatRequest) (<-chan *StreamChunk, error)
}

// ========== Provider 注册中心 ==========

// Registry Provider 注册中心：按模型名查找对应的 Provider 实例
type Registry struct {
	mu        sync.RWMutex
	providers map[string]Provider // key: provider name → Provider
	modelMap  map[string]Provider // key: model name → Provider
}

// NewRegistry 根据配置创建并初始化所有 Provider
func NewRegistry(cfg []config.ProviderConfig) *Registry {
	r := &Registry{
		providers: make(map[string]Provider),
		modelMap:  make(map[string]Provider),
	}

	for _, pc := range cfg {
		p := createProvider(pc)
		if p == nil {
			fmt.Printf("[Provider] 跳过无效配置: %s\n", pc.Name)
			continue
		}
		r.providers[pc.Name] = p
		// 建立 模型名 → Provider 的映射
		for _, model := range pc.Models {
			r.modelMap[model.Name] = p
		}
		modelNames := make([]string, len(pc.Models))
		for i, m := range pc.Models {
			modelNames[i] = m.Name
		}
		fmt.Printf("[Provider] 已注册: %s → 模型 %v\n", pc.Name, modelNames)
	}

	return r
}

// GetByModel 根据模型名获取 Provider（如 "gpt-4o" → *OpenAIAdapter）
func (r *Registry) GetByModel(model string) (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	//p 就是具体的模型厂商适配器实例
	// （比如 OpenAIAdapter、DeepSeekAdapter），而它能被赋给 p 这个变量，正是因为它实现了 Provider 这个接口。
	p, ok := r.modelMap[model]
	if !ok {
		return nil, fmt.Errorf("未找到模型 %s 对应的 Provider", model)
	}
	return p, nil
}

// GetByName 根据 Provider 名获取实例
func (r *Registry) GetByName(name string) (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	p, ok := r.providers[name]
	if !ok {
		return nil, fmt.Errorf("未找到 Provider: %s", name)
	}
	return p, nil
}

// createProvider 根据配置创建具体的 Provider 实例
func createProvider(cfg config.ProviderConfig) Provider {
	switch cfg.Name {
	case "openai":
		return NewOpenAIAdapter(cfg)
	case "deepseek":
		return NewDeepSeekAdapter(cfg)
	case "zhipu":
		return NewZhipuAdapter(cfg)
	default:
		return nil
	}
}
