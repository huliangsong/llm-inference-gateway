// Package billing 企业级计费引擎 — 预授权 + 结算 两阶段模式
//
// 大厂标准计费流程 (对标 Stripe/AWS 的 auth-capture 模式):
//
//   ┌─────────────────────────────────────────────────────────────┐
//   │  ① PreAuth (预授权/预留)                                     │
//   │     • 用 tiktoken 精确计数输入 → 预估费用                     │
//   │     • 检查余额 → 余额不够直接 402 Payment Required            │
//   │     • 余额够 → 预留额度 (api_keys.used_tokens += estimated)   │
//   │                                                             │
//   │  ② Execute (执行调用)                                        │
//   │     • 调 LLM API                                             │
//   │     • 成功 → 进入 Settlement                                 │
//   │     • 失败 → 释放预留 (api_keys.used_tokens -= estimated)    │
//   │                                                             │
//   │  ③ Settlement (结算)                                         │
//   │     • 拿到 LLM 返回的实际 usage.prompt_tokens/completion_tokens│
//   │     • 差异处理:                                              │
//   │       - 实际 < 预估 → 退还差额 (used_tokens -= diff)          │
//   │       - 实际 > 预估 → 补扣差额 (used_tokens += diff)          │
//   │       - 补扣后超限额 → 记录超额日志 (不拦截, 用户体验优先)     │
//   │                                                             │
//   │  ④ Audit (记录)                                              │
//   │     • INSERT INTO token_usage (预估值 + 实际值 + 差异)        │
//   └─────────────────────────────────────────────────────────────┘
//
// 面试金句:
//   "我实现的不是简单的'调完扣钱'，是 Stripe 同款的预授权+结算两阶段模式。
//    预授权保证不超支，结算按实际用量精确扣费，差异自动退还或补扣。"
package billing

import (
	"fmt"

	"gateway/pkg/pricing"
	"gateway/pkg/tokenizer"
)

// ========== 预授权 ==========

// PreAuthRequest 预授权请求
type PreAuthRequest struct {
	Model    string              // 模型名
	Messages []tokenizer.Message // 对话消息
	MaxTokens int                // 用户指定的 max_tokens, 0 表示不限制
}

// PreAuthResult 预授权结果
type PreAuthResult struct {
	// Token 估算
	PromptTokens     int // 预估输入 Token (精确值, 来自 tiktoken)
	MaxCompletionTokens int // 最大输出 Token (max_tokens 或模型默认上限)
	EstimatedTotalTokens int // 预估总 Token

	// 费用估算
	EstimatedMaxCost float64 // 预估最大费用 = prompt_cost + completion_cost(max)
	CostPer1KPrompt  float64 // 输入单价
	CostPer1KCompletion float64 // 输出单价

	Allowed bool   // 余额是否够用
	Reason  string // 拒绝原因(Allowed=false时)
}

// PreAuth 预授权：估算费用并检查余额
// 返回预授权结果，调用方根据 Allowed 决定是否继续
func PreAuth(req PreAuthRequest, remainingQuota int64) PreAuthResult {
	// 1. tiktoken 精确计数输入 Token
	promptTokens := 0
	for _, msg := range req.Messages {
		promptTokens += tokenizer.CountTokens(req.Model, msg.Role)
		promptTokens += tokenizer.CountTokens(req.Model, msg.Content)
	}
	promptTokens += len(req.Messages)*4 + 3 // 消息格式开销

	if promptTokens < 10 {
		promptTokens = 10
	}

	// 2. 最大输出 Token 数
	// 取用户指定的 max_tokens 和模型默认上限的较小值
	maxCompletion := req.MaxTokens
	if maxCompletion <= 0 {
		maxCompletion = 4096 // 默认上限
	}
	// 模型级别上限
	modelMaxTokens := pricing.GetModelMaxTokens(req.Model)
	if maxCompletion > modelMaxTokens {
		maxCompletion = modelMaxTokens
	}

	// 3. 费用估算
	price, ok := pricing.GetPrice(req.Model)
	if !ok {
		return PreAuthResult{
			Allowed: false,
			Reason:  fmt.Sprintf("模型 %s 未定价", req.Model),
		}
	}

	estimatedPromptCost := float64(promptTokens) / 1000.0 * price.Prompt
	estimatedCompletionCost := float64(maxCompletion) / 1000.0 * price.Completion
	estimatedMaxCost := estimatedPromptCost + estimatedCompletionCost

	// 4. 余额检查
	estimatedTotalTokens := promptTokens + maxCompletion
	if remainingQuota < int64(estimatedTotalTokens) {
		return PreAuthResult{
			PromptTokens:        promptTokens,
			MaxCompletionTokens: maxCompletion,
			EstimatedTotalTokens: estimatedTotalTokens,
			EstimatedMaxCost:    estimatedMaxCost,
			CostPer1KPrompt:     price.Prompt,
			CostPer1KCompletion: price.Completion,
			Allowed:             false,
			Reason: fmt.Sprintf(
				"月度配额不足: 预估 %d Token, 剩余 %d Token",
				estimatedTotalTokens, remainingQuota,
			),
		}
	}

	return PreAuthResult{
		PromptTokens:        promptTokens,
		MaxCompletionTokens: maxCompletion,
		EstimatedTotalTokens: estimatedTotalTokens,
		EstimatedMaxCost:    estimatedMaxCost,
		CostPer1KPrompt:     price.Prompt,
		CostPer1KCompletion: price.Completion,
		Allowed:             true,
	}
}

// ========== 结算 ==========

// SettlementRequest 结算请求
type SettlementRequest struct {
	Model               string // 模型名
	PreAuth             PreAuthResult
	ActualPromptTokens     int  // LLM 返回的实际 prompt_tokens
	ActualCompletionTokens int  // LLM 返回的实际 completion_tokens
	Cached              bool  // 是否来自缓存
}

// SettlementResult 结算结果
type SettlementResult struct {
	// 实际用量
	ActualPromptTokens     int
	ActualCompletionTokens int
	ActualTotalTokens      int

	// 实际费用
	ActualCost float64

	// 差异处理
	DeltaTokens int64   // 实际 - 预估 (正=补扣, 负=退还)
	DeltaCost   float64 // 实际费用 - 预估费用
	SettlementType string // "exact"(分毫不差) / "refund"(退还) / "additional"(补扣)

	// 审计
	IsOverQuota bool   // 补扣后是否超限额
	Summary     string // 结算摘要 (日志用)
}

// Settle 结算：根据 LLM 返回的实际用量精确结算
// 这是 Stripe/AWS 同款的 capture 阶段
func Settle(req SettlementRequest) SettlementResult {
	actualPrompt := req.ActualPromptTokens
	actualCompletion := req.ActualCompletionTokens
	actualTotal := actualPrompt + actualCompletion

	// 1. 计算实际费用
	actualCost := pricing.CalculateCost(req.Model, actualPrompt, actualCompletion)

	// 2. 差异计算
	estimated := req.PreAuth.EstimatedTotalTokens
	estimatedCost := req.PreAuth.EstimatedMaxCost

	deltaTokens := int64(actualTotal - estimated)
	deltaCost := actualCost - estimatedCost

	// 3. 结算类型判定
	var settlementType string
	switch {
	case deltaTokens == 0:
		settlementType = "exact"
	case deltaTokens < 0:
		settlementType = "refund"
	default:
		settlementType = "additional"
	}

	// 4. 生成摘要
	summary := fmt.Sprintf(
		"model=%s est=%d tok real=%d tok (Δ%+d) est=$%.6f real=$%.6f (Δ$%+.6f) type=%s",
		req.Model, estimated, actualTotal, deltaTokens,
		estimatedCost, actualCost, deltaCost, settlementType,
	)

	return SettlementResult{
		ActualPromptTokens:     actualPrompt,
		ActualCompletionTokens: actualCompletion,
		ActualTotalTokens:      actualTotal,
		ActualCost:             actualCost,
		DeltaTokens:            deltaTokens,
		DeltaCost:              deltaCost,
		SettlementType:         settlementType,
		Summary:                summary,
	}
}

// ========== 退款 (LLM调用失败时释放预留) ==========

// RefundResult 退款结果
type RefundResult struct {
	RefundTokens int64   // 退还的 Token 数
	RefundCost   float64 // 退还的费用
	Reason       string  // 退款原因
}

// Refund 释放预授权 (LLM 调用失败时调用)
// 退还全部预估 Token
func Refund(preAuth PreAuthResult, reason string) RefundResult {
	return RefundResult{
		RefundTokens: int64(preAuth.EstimatedTotalTokens),
		RefundCost:   preAuth.EstimatedMaxCost,
		Reason:       reason,
	}
}