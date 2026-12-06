// Package tokenizer 企业级 Token 计数器
//
// 大厂标准做法：
//   1. 用模型对应的 tokenizer 精确计数，不用字符数估算
//   2. 不同模型用不同编码器 (GPT-4o→o200k_base, GPT-4→cl100k_base, DeepSeek→o200k_base兼容)
//   3. 封装为接口，上层不关心底层用什么编码器
//
// 集成了 OpenAI 官方的 tiktoken 算法 (Go 移植版)
package tokenizer

import (
	"fmt"
	"sync"

	"github.com/pkoukk/tiktoken-go"
)

// ========== 接口 ==========

// TokenCounter Token 计数器接口
// 每个模型类型对应一个实现了此接口的计数器
type TokenCounter interface {
	// CountTokens 计算文本的精确 Token 数
	CountTokens(text string) int

	// CountMessagesTokens 计算多轮对话的 Token 数
	// 包含消息格式开销 (role 标签、分隔符等)
	CountMessagesTokens(messages []Message) int
}

// Message 对话消息
type Message struct {
	Role    string // system / user / assistant
	Content string
}

// ========== tiktoken 实现 ==========

// TiktokenCounter 基于 OpenAI tiktoken 的精确计数器
// 支持: o200k_base (GPT-4o), cl100k_base (GPT-4/3.5), p50k_base (旧模型)
type TiktokenCounter struct {
	encoding *tiktoken.Tiktoken
	model    string
}

// NewTiktokenCounter 根据模型名创建对应的计数器
// 自动选择正确的编码器
func NewTiktokenCounter(model string) (*TiktokenCounter, error) {
	encodingName := getEncodingForModel(model)

	enc, err := tiktoken.GetEncoding(encodingName)
	if err != nil {
		return nil, fmt.Errorf("tiktoken 初始化失败 (encoding=%s): %w", encodingName, err)
	}

	return &TiktokenCounter{
		encoding: enc,
		model:    model,
	}, nil
}

func (tc *TiktokenCounter) CountTokens(text string) int {
	tokens := tc.encoding.Encode(text, nil, nil)
	return len(tokens)
}

func (tc *TiktokenCounter) CountMessagesTokens(messages []Message) int {
	// 使用 OpenAI 官方的消息 Token 计数公式
	// 参考: https://github.com/openai/openai-cookbook/blob/main/examples/How_to_count_tokens_with_tiktoken.ipynb

	tokensPerMessage := 3 // 每条消息有固定格式开销: <|start|>role<|end|>content<|end|>
	tokensPerName := 1

	total := 0
	for _, msg := range messages {
		total += tokensPerMessage
		total += tc.CountTokens(msg.Role)
		total += tc.CountTokens(msg.Content)
		total += tokensPerName // role 名称的开销
	}
	total += 3 // 每次请求的固定开销: <|start|>assistant<|end|>

	return total
}

// ========== 模型 → 编码器映射 ==========

// getEncodingForModel 根据模型名返回 tiktoken 编码器名称
// 参考 OpenAI 官方文档: https://platform.openai.com/docs/guides/tokens
func getEncodingForModel(model string) string {
	switch {
	// GPT-4o 系列 → o200k_base
	case contains(model, "gpt-4o"), contains(model, "gpt-4.1"):
		return "o200k_base"

	// GPT-4 系列 → cl100k_base
	case contains(model, "gpt-4"), contains(model, "gpt-3.5"):
		return "cl100k_base"

	// DeepSeek 兼容 o200k_base (DeepSeek tokenizer 近似 OpenAI GPT-4o)
	case contains(model, "deepseek"):
		return "o200k_base"

	// 智谱 GLM → cl100k_base (兼容 OpenAI)
	case contains(model, "glm"):
		return "cl100k_base"

	// 默认使用 o200k_base (最新的编码器，兼容性最好)
	default:
		return "o200k_base"
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchSubstring(s, substr)
}

func searchSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// ========== 注册中心 ==========

// Registry Token 计数器注册中心
// 缓存已创建的计数器，避免重复初始化
type Registry struct {
	mu      sync.RWMutex
	counter map[string]TokenCounter // model → counter
}

// NewRegistry 创建计数器注册中心
func NewRegistry() *Registry {
	return &Registry{
		counter: make(map[string]TokenCounter),
	}
}

// GetOrCreate 获取或创建指定模型的计数器
func (r *Registry) GetOrCreate(model string) (TokenCounter, error) {
	r.mu.RLock()
	if c, ok := r.counter[model]; ok {
		r.mu.RUnlock()
		return c, nil
	}
	r.mu.RUnlock()

	// 创建新的计数器
	r.mu.Lock()
	defer r.mu.Unlock()

	// 双重检查
	if c, ok := r.counter[model]; ok {
		return c, nil
	}

	c, err := NewTiktokenCounter(model)
	if err != nil {
		return nil, err
	}

	r.counter[model] = c
	return c, nil
}

// ========== 全局默认实例 ==========

var DefaultRegistry = NewRegistry()

// CountTokens 便捷函数：用默认注册中心计数
func CountTokens(model, text string) int {
	c, err := DefaultRegistry.GetOrCreate(model)
	if err != nil {
		// tiktoken 不可用时降级为字符估算
		return fallbackEstimate(text)
	}
	return c.CountTokens(text)
}

// CountMessagesTokens 便捷函数：用默认注册中心计数消息
func CountMessagesTokens(model string, messages []Message) int {
	c, err := DefaultRegistry.GetOrCreate(model)
	if err != nil {
		// tiktoken 不可用时降级为字符估算
		return fallbackEstimateMessages(messages)
	}
	return c.CountMessagesTokens(messages)
}

// ========== 降级方案 ==========

// fallbackEstimate 降级估算 (tiktoken 不可用时)
// 面试话术: "这是兜底方案——正常走 tiktoken 精确计数，极端情况下降级为估算"
func fallbackEstimate(text string) int {
	chars := len([]rune(text))
	// 中英文混合粗略估算: 中文≈1.5字符/token, 英文≈4字符/token
	// 取中间值 ≈ 2.5 字符/token
	tokens := chars/2 + chars/4
	if tokens < 1 {
		tokens = 1
	}
	return tokens
}

func fallbackEstimateMessages(messages []Message) int {
	total := 0
	for _, msg := range messages {
		total += fallbackEstimate(msg.Role)
		total += fallbackEstimate(msg.Content)
		total += 4 // 格式开销
	}
	total += 3
	if total < 10 {
		total = 10
	}
	return total
}