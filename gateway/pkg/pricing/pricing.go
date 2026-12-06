// Package pricing 模型定价索引 — 全配置驱动, 零硬编码
//
// 数据来源: config.yaml → ProviderConfig.Models[]
// Init() 在启动时调用一次, 构建内存索引供全链路使用
//
// 面试金句:
//   "降级候选列表、重试升级链、模型广场——全部从 yaml 配置驱动。
//    加新模型不用改代码，运维改 yaml + 热加载即可。"
package pricing

import (
	"sort"
	"sync"

	"gateway/internal/config"
)

// Tier 能力等级
type Tier int

const (
	TierBudget   Tier = 1
	TierStandard Tier = 2
	TierPremium  Tier = 3
)

func parseTier(s string) Tier {
	switch s {
	case "premium":
		return TierPremium
	case "standard":
		return TierStandard
	default:
		return TierBudget
	}
}

// ============================================================================
// ModelEntry — 模型完整元数据 (从 yaml 构建, 全链路共享)
// ============================================================================

type ModelEntry struct {
	Model           string
	Provider        string
	Tier            Tier
	PromptPrice     float64
	CompletionPrice float64
	MaxTokens       int
	RetryModel      string   // 质量不合格时升级到此模型, 空=无升级
	MaxRetries      int      // 最多重试次数
}

// DegradationOption 降级候选项
type DegradationOption struct {
	Model    string
	Provider string
	Tier     Tier
	Cost     float64
	Priority int
}

// ============================================================================
// 内存索引
// ============================================================================

var (
	mu       sync.RWMutex
	modelMap map[string]ModelEntry // model name → entry
)

// Init 从 ProviderConfig 初始化定价索引 (启动时调用一次)
func Init(providers []config.ProviderConfig) {
	mu.Lock()
	defer mu.Unlock()

	modelMap = make(map[string]ModelEntry)
	for _, pc := range providers {
		for _, m := range pc.Models {
			modelMap[m.Name] = ModelEntry{
				Model:           m.Name,
				Provider:        pc.Name,
				Tier:            parseTier(m.Tier),
				PromptPrice:     m.PromptPrice,
				CompletionPrice: m.CompletionPrice,
				MaxTokens:       m.MaxTokens,
				RetryModel:      m.RetryModel,
				MaxRetries:      m.MaxRetries,
			}
		}
	}
}

// ============================================================================
// 查询方法
// ============================================================================

// GetPrice 获取模型定价
func GetPrice(model string) (Price, bool) {
	mu.RLock()
	defer mu.RUnlock()
	e, ok := modelMap[model]
	return Price{Prompt: e.PromptPrice, Completion: e.CompletionPrice}, ok
}

// GetModelMaxTokens 模型最大上下文长度
func GetModelMaxTokens(model string) int {
	mu.RLock()
	defer mu.RUnlock()
	if e, ok := modelMap[model]; ok {
		return e.MaxTokens
	}
	return 4096
}

// GetModelTier 模型能力等级
func GetModelTier(model string) Tier {
	mu.RLock()
	defer mu.RUnlock()
	if e, ok := modelMap[model]; ok {
		return e.Tier
	}
	return TierBudget
}

// GetRetryModel 获取质量不合格时的升级模型
// 返回空字符串表示没有可升级的模型 (已到顶)
func GetRetryModel(model string) string {
	mu.RLock()
	defer mu.RUnlock()
	if e, ok := modelMap[model]; ok {
		return e.RetryModel
	}
	return ""
}

// GetMaxRetries 获取模型允许的最大重试次数
func GetMaxRetries(model string) int {
	mu.RLock()
	defer mu.RUnlock()
	if e, ok := modelMap[model]; ok {
		return e.MaxRetries
	}
	return 0
}

// GetProvider 获取模型所属的 Provider 名称
func GetProvider(model string) string {
	mu.RLock()
	defer mu.RUnlock()
	if e, ok := modelMap[model]; ok {
		return e.Provider
	}
	return ""
}

// ============================================================================
// 降级候选查找
// ============================================================================

// FindDegradationCandidates 找同级/升级的降级候选 (按成本排序, 不同 Provider 优先)
func FindDegradationCandidates(model string) []DegradationOption {
	mu.RLock()
	defer mu.RUnlock()

	current, ok := modelMap[model]
	if !ok {
		return nil
	}

	var candidates []DegradationOption
	for name, entry := range modelMap {
		if name == model {
			continue
		}
		if entry.Tier < current.Tier {
			continue // 不降级到更低等级
		}
		boost := 0
		if entry.Provider != current.Provider {
			boost = 1 // 跨 Provider 优先 (独立故障域)
		}
		candidates = append(candidates, DegradationOption{
			Model:    name,
			Provider: entry.Provider,
			Tier:     entry.Tier,
			Cost:     (entry.PromptPrice + entry.CompletionPrice) / 2,
			Priority: boost,
		})
	}

	sortOption(candidates)
	return candidates
}

// FindAnyAvailable 找所有可用模型 (不限 Tier, L3 紧急兜底用)
func FindAnyAvailable() []DegradationOption {
	mu.RLock()
	defer mu.RUnlock()

	var candidates []DegradationOption
	for name, entry := range modelMap {
		candidates = append(candidates, DegradationOption{
			Model:    name,
			Provider: entry.Provider,
			Tier:     entry.Tier,
			Cost:     (entry.PromptPrice + entry.CompletionPrice) / 2,
		})
	}
	sortOption(candidates)
	return candidates
}

// ============================================================================
// 费用计算
// ============================================================================

type Price struct {
	Prompt     float64
	Completion float64
}

func CalculateCost(model string, promptTokens, completionTokens int) float64 {
	p, ok := GetPrice(model)
	if !ok {
		return 0
	}
	return float64(promptTokens)/1000.0*p.Prompt + float64(completionTokens)/1000.0*p.Completion
}

// ============================================================================
// 模型广场
// ============================================================================

type ModelMeta struct {
	ID              string
	Provider        string
	Tier            Tier
	PromptPrice     float64
	CompletionPrice float64
	AvgPrice        float64
	MaxTokens       int
	RetryModel      string
}

func AllModels() []ModelMeta {
	mu.RLock()
	defer mu.RUnlock()

	models := make([]ModelMeta, 0, len(modelMap))
	for name, e := range modelMap {
		models = append(models, ModelMeta{
			ID: name, Provider: e.Provider, Tier: e.Tier,
			PromptPrice: e.PromptPrice, CompletionPrice: e.CompletionPrice,
			AvgPrice: (e.PromptPrice + e.CompletionPrice) / 2,
			MaxTokens: e.MaxTokens, RetryModel: e.RetryModel,
		})
	}
	// 按价格排序
	sort.Slice(models, func(i, j int) bool {
		return models[i].AvgPrice < models[j].AvgPrice
	})
	return models
}

// ============================================================================
// 排序
// ============================================================================

func sortOption(opts []DegradationOption) {
	sort.Slice(opts, func(i, j int) bool {
		if opts[i].Priority != opts[j].Priority {
			return opts[i].Priority > opts[j].Priority // 高优先在前
		}
		return opts[i].Cost < opts[j].Cost // 低成本在前
	})
}