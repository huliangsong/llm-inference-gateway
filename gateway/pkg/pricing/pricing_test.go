package pricing

import (
	"gateway/internal/config"
	"testing"
)

func testProviders() []config.ProviderConfig {
	return []config.ProviderConfig{
		{
			Name: "openai",
			Models: []config.ModelConfig{
				{Name: "gpt-4o", Tier: "premium", PromptPrice: 0.00250, CompletionPrice: 0.01000, MaxTokens: 128000, RetryModel: "", MaxRetries: 1},
				{Name: "gpt-4o-mini", Tier: "standard", PromptPrice: 0.00015, CompletionPrice: 0.00060, MaxTokens: 128000, RetryModel: "gpt-4o", MaxRetries: 1},
			},
		},
		{
			Name: "deepseek",
			Models: []config.ModelConfig{
				{Name: "deepseek-chat", Tier: "standard", PromptPrice: 0.00014, CompletionPrice: 0.00028, MaxTokens: 64000, RetryModel: "deepseek-reasoner", MaxRetries: 1},
				{Name: "deepseek-reasoner", Tier: "premium", PromptPrice: 0.00055, CompletionPrice: 0.00219, MaxTokens: 64000, RetryModel: "gpt-4o", MaxRetries: 1},
			},
		},
		{
			Name: "zhipu",
			Models: []config.ModelConfig{
				{Name: "glm-4-flash", Tier: "budget", PromptPrice: 0.00000, CompletionPrice: 0.00000, MaxTokens: 128000, RetryModel: "glm-4-plus", MaxRetries: 1},
				{Name: "glm-4-plus", Tier: "premium", PromptPrice: 0.00700, CompletionPrice: 0.00700, MaxTokens: 128000, RetryModel: "gpt-4o", MaxRetries: 1},
			},
		},
	}
}

func TestInit(t *testing.T) {
	Init(testProviders())

	price, ok := GetPrice("gpt-4o")
	if !ok {
		t.Fatal("gpt-4o should exist after Init")
	}
	if price.Prompt != 0.00250 || price.Completion != 0.01000 {
		t.Errorf("gpt-4o price mismatch: prompt=%f completion=%f", price.Prompt, price.Completion)
	}
	t.Logf("Init OK: gpt-4o prompt=$%.5f completion=$%.5f", price.Prompt, price.Completion)
}

func TestFindDegradationCandidates_PremiumOnly(t *testing.T) {
	Init(testProviders())

	// gpt-4o (premium, Tier=3) → 候选只有 premium 模型
	candidates := FindDegradationCandidates("gpt-4o")
	for _, c := range candidates {
		if c.Tier < TierPremium {
			t.Errorf("premium model should not have candidates with lower tier: %s (tier=%d)", c.Model, c.Tier)
		}
	}
	t.Logf("gpt-4o degradation candidates (%d):", len(candidates))
	for _, c := range candidates {
		t.Logf("  %s (%s) tier=%d cost=$%.5f priority=%d", c.Model, c.Provider, c.Tier, c.Cost, c.Priority)
	}
}

func TestFindDegradationCandidates_StandardAllowsStandardAndUp(t *testing.T) {
	Init(testProviders())

	// deepseek-chat (standard, Tier=2) → 候选: standard + premium
	candidates := FindDegradationCandidates("deepseek-chat")
	for _, c := range candidates {
		if c.Tier < TierStandard {
			t.Errorf("standard model should not have budget candidates: %s (tier=%d)", c.Model, c.Tier)
		}
	}
	t.Logf("deepseek-chat degradation candidates (%d):", len(candidates))
	for _, c := range candidates {
		t.Logf("  %s (%s) tier=%d cost=$%.5f", c.Model, c.Provider, c.Tier, c.Cost)
	}
}

func TestFindDegradationCandidates_CrossProviderFirst(t *testing.T) {
	Init(testProviders())

	candidates := FindDegradationCandidates("gpt-4o")
	if len(candidates) < 2 {
		t.Skip("not enough candidates to test ordering")
	}

	// 跨厂商 (priority=1) 应该排在同厂商 (priority=0) 前面
	if candidates[0].Priority < candidates[1].Priority {
		t.Error("cross-provider candidates should be prioritized")
	}
	t.Logf("First candidate: %s (provider=%s, priority=%d)", candidates[0].Model, candidates[0].Provider, candidates[0].Priority)
}

func TestGetRetryModel(t *testing.T) {
	Init(testProviders())

	tests := []struct {
		model    string
		expected string
	}{
		{"gpt-4o-mini", "gpt-4o"},
		{"deepseek-chat", "deepseek-reasoner"},
		{"deepseek-reasoner", "gpt-4o"},
		{"glm-4-flash", "glm-4-plus"},
		{"glm-4-plus", "gpt-4o"},
		{"gpt-4o", ""}, // 到顶了
	}

	for _, tt := range tests {
		got := GetRetryModel(tt.model)
		if got != tt.expected {
			t.Errorf("GetRetryModel(%s) = %q, want %q", tt.model, got, tt.expected)
		}
	}
	t.Log("✅ All retry model chains verified")
}

func TestGetMaxRetries(t *testing.T) {
	Init(testProviders())

	if r := GetMaxRetries("gpt-4o"); r != 1 {
		t.Errorf("gpt-4o maxRetries should be 1, got %d", r)
	}
	if r := GetMaxRetries("unknown"); r != 0 {
		t.Errorf("unknown model should get 0 maxRetries, got %d", r)
	}
}

func TestFindAnyAvailable(t *testing.T) {
	Init(testProviders())

	all := FindAnyAvailable()
	if len(all) != 6 {
		t.Errorf("expected 6 models, got %d", len(all))
	}

	// 应该按成本升序
	for i := 1; i < len(all); i++ {
		if all[i].Cost < all[i-1].Cost {
			t.Errorf("candidates not sorted by cost: %s(cost=$%.5f) before %s(cost=$%.5f)",
				all[i-1].Model, all[i-1].Cost, all[i].Model, all[i].Cost)
			break
		}
	}
	t.Logf("FindAnyAvailable: %d models, cheapest=%s($%.6f)", len(all), all[0].Model, all[0].Cost)
}

func TestCalculateCost(t *testing.T) {
	Init(testProviders())

	cost := CalculateCost("gpt-4o", 1000, 2000)
	expected := 1000.0/1000.0*0.00250 + 2000.0/1000.0*0.01000 // = 0.00250 + 0.02000 = 0.02250

	if cost < expected-0.0001 || cost > expected+0.0001 {
		t.Errorf("CalculateCost: expected ~$%.6f, got $%.6f", expected, cost)
	}
	t.Logf("CalculateCost(gpt-4o, 1000 in, 2000 out) = $%.6f", cost)
}

// ========== Benchmark ==========

func BenchmarkFindDegradationCandidates(b *testing.B) {
	Init(testProviders())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		FindDegradationCandidates("gpt-4o")
	}
}

func BenchmarkFindAnyAvailable(b *testing.B) {
	Init(testProviders())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		FindAnyAvailable()
	}
}