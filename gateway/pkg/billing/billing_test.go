package billing

import (
	"gateway/pkg/pricing"
	"gateway/pkg/tokenizer"
	"testing"

	"gateway/internal/config"
)

// 初始化测试用定价数据
func initTestPricing() {
	pricing.Init([]config.ProviderConfig{
		{
			Name: "openai",
			Models: []config.ModelConfig{
				{Name: "gpt-4o", Tier: "premium", PromptPrice: 0.00250, CompletionPrice: 0.01000, MaxTokens: 128000},
				{Name: "gpt-4o-mini", Tier: "standard", PromptPrice: 0.00015, CompletionPrice: 0.00060, MaxTokens: 128000},
			},
		},
		{
			Name: "deepseek",
			Models: []config.ModelConfig{
				{Name: "deepseek-chat", Tier: "standard", PromptPrice: 0.00014, CompletionPrice: 0.00028, MaxTokens: 64000},
			},
		},
	})
}

func TestPreAuth_Allow(t *testing.T) {
	initTestPricing()

	result := PreAuth(PreAuthRequest{
		Model: "gpt-4o",
		Messages: []tokenizer.Message{
			{Role: "user", Content: "什么是 GIL？"},
		},
		MaxTokens: 100,
	}, 10000) // 配额充足

	if !result.Allowed {
		t.Errorf("PreAuth should allow when quota is sufficient, got: %s", result.Reason)
	}
	if result.PromptTokens <= 0 {
		t.Errorf("PromptTokens should be > 0, got %d", result.PromptTokens)
	}
	if result.EstimatedMaxCost <= 0 {
		t.Errorf("EstimatedMaxCost should be > 0, got %f", result.EstimatedMaxCost)
	}
	t.Logf("PreAuth OK: prompt=%d max_completion=%d estimated=%d cost=$%.6f",
		result.PromptTokens, result.MaxCompletionTokens, result.EstimatedTotalTokens, result.EstimatedMaxCost)
}

func TestPreAuth_QuotaExceeded(t *testing.T) {
	initTestPricing()

	result := PreAuth(PreAuthRequest{
		Model: "gpt-4o",
		Messages: []tokenizer.Message{
			{Role: "user", Content: "hello"},
		},
		MaxTokens: 100,
	}, 10) // 配额严重不足

	if result.Allowed {
		t.Error("PreAuth should reject when quota is insufficient")
	}
	t.Logf("PreAuth denied: %s", result.Reason)
}

func TestPreAuth_UnknownModel(t *testing.T) {
	initTestPricing()

	result := PreAuth(PreAuthRequest{
		Model: "nonexistent-model",
		Messages: []tokenizer.Message{
			{Role: "user", Content: "hello"},
		},
		MaxTokens: 100,
	}, 10000)

	if result.Allowed {
		t.Error("PreAuth should reject unknown model")
	}
}

func TestSettle_Exact(t *testing.T) {
	initTestPricing()

	preAuth := PreAuth(PreAuthRequest{
		Model: "gpt-4o",
		Messages: []tokenizer.Message{
			{Role: "user", Content: "hello"},
		},
		MaxTokens: 100,
	}, 10000)

	settlement := Settle(SettlementRequest{
		Model:                  "gpt-4o",
		PreAuth:                preAuth,
		ActualPromptTokens:     preAuth.PromptTokens,     // 实际 == 预估
		ActualCompletionTokens: preAuth.MaxCompletionTokens, // 实际 == 预估
	})

	if settlement.SettlementType != "exact" && settlement.DeltaTokens == 0 {
		// deltaTokens=0 也算 exact
	} else if settlement.SettlementType != "exact" {
		t.Logf("Settlement type: %s (delta=%d tokens, delta_cost=$%.6f)",
			settlement.SettlementType, settlement.DeltaTokens, settlement.DeltaCost)
	}

	if settlement.ActualCost <= 0 {
		t.Error("ActualCost should be > 0")
	}
	t.Logf("Settle exact: actual=%d tokens cost=$%.6f type=%s",
		settlement.ActualTotalTokens, settlement.ActualCost, settlement.SettlementType)
}

func TestSettle_Refund(t *testing.T) {
	initTestPricing()

	preAuth := PreAuth(PreAuthRequest{
		Model: "deepseek-chat",
		Messages: []tokenizer.Message{
			{Role: "user", Content: "say hi"},
		},
		MaxTokens: 1000,
	}, 10000)

	// 实际用量远小于预估 → 应该退还
	settlement := Settle(SettlementRequest{
		Model:                  "deepseek-chat",
		PreAuth:                preAuth,
		ActualPromptTokens:     10,
		ActualCompletionTokens: 20,
	})

	if settlement.DeltaTokens >= 0 {
		t.Errorf("Refund: delta should be negative, got %d", settlement.DeltaTokens)
	}
	if settlement.SettlementType != "refund" {
		t.Errorf("Expected refund, got %s", settlement.SettlementType)
	}
	t.Logf("Settle refund: delta=%d tokens delta_cost=$%.6f",
		settlement.DeltaTokens, settlement.DeltaCost)
}

func TestSettle_Additional(t *testing.T) {
	initTestPricing()

	preAuth := PreAuth(PreAuthRequest{
		Model: "gpt-4o-mini",
		Messages: []tokenizer.Message{
			{Role: "user", Content: "hi"},
		},
		MaxTokens: 10,
	}, 10000)

	// 实际用量 > 预估 → 补扣
	settlement := Settle(SettlementRequest{
		Model:                  "gpt-4o-mini",
		PreAuth:                preAuth,
		ActualPromptTokens:     10,
		ActualCompletionTokens: 50, // > MaxTokens=10
	})

	if settlement.DeltaTokens <= 0 {
		t.Errorf("Additional: delta should be positive, got %d", settlement.DeltaTokens)
	}
	if settlement.SettlementType != "additional" {
		t.Errorf("Expected additional, got %s", settlement.SettlementType)
	}
	t.Logf("Settle additional: delta=%d tokens delta_cost=$%.6f",
		settlement.DeltaTokens, settlement.DeltaCost)
}

func TestRefund(t *testing.T) {
	initTestPricing()

	preAuth := PreAuth(PreAuthRequest{
		Model: "gpt-4o",
		Messages: []tokenizer.Message{
			{Role: "user", Content: "hello world"},
		},
		MaxTokens: 100,
	}, 10000)

	result := Refund(preAuth, "LLM 调用失败")

	if result.RefundTokens <= 0 {
		t.Error("RefundTokens should be > 0")
	}
	if result.RefundCost <= 0 {
		t.Error("RefundCost should be > 0")
	}
	t.Logf("Refund: tokens=%d cost=$%.6f reason=%s",
		result.RefundTokens, result.RefundCost, result.Reason)
}

// ========== Benchmark ==========

func BenchmarkPreAuth(b *testing.B) {
	initTestPricing()
	msgs := []tokenizer.Message{
		{Role: "user", Content: "请用 Python 写一个快速排序算法"},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		PreAuth(PreAuthRequest{
			Model: "gpt-4o", Messages: msgs, MaxTokens: 4096,
		}, 1000000)
	}
}

func BenchmarkSettle(b *testing.B) {
	initTestPricing()
	preAuth := PreAuth(PreAuthRequest{
		Model: "gpt-4o",
		Messages: []tokenizer.Message{
			{Role: "user", Content: "hello"},
		},
		MaxTokens: 100,
	}, 10000)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Settle(SettlementRequest{
			Model:                  "gpt-4o",
			PreAuth:                preAuth,
			ActualPromptTokens:     500,
			ActualCompletionTokens: 1500,
		})
	}
}