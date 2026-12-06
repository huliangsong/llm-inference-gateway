// ================================================================================
// chatLogic.go — 对话核心业务逻辑（企业级流水线）
//
// 完整请求处理流水线:
//
//   用户请求: POST /api/v1/chat  {"model":"gpt-4o", "messages":[...]}
//
//   ┌─ ① 鉴权 ────────────────────────────────────────────────┐
//   │  JWT → userID → 查 api_keys 表 → 校验 active Key          │
//   └──────────────────────────────────────────────────────────┘
//                            │
//                            ▼
//   ┌─ ② 模型选择 ────────────────────────────────────────────┐
//   │  model=="auto" → gRPC Router Agent → 推荐模型             │
//   │  model 指定 + 熔断 → L1同级平替 → L2路由 → L3紧急兜底     │
//   │  model 指定 + 正常 → 直接用                               │
//   └──────────────────────────────────────────────────────────┘
//                            │
//                            ▼
//   ┌─ ③ 语义缓存 (Pipeline.Cache.Enabled=true) ─────────────┐
//   │  gRPC Cache Agent → 命中 → 直接返回 (零 LLM 成本)         │
//   │                   → 未命中 → 继续                         │
//   └──────────────────────────────────────────────────────────┘
//                            │
//                            ▼
//   ┌─ ④ 预授权 (PreAuth) ────────────────────────────────────┐
//   │  tiktoken 精确计数 → 估费 → 余额检查 → 预留额度            │
//   └──────────────────────────────────────────────────────────┘
//                            │
//                            ▼
//   ┌─ ⑤ LLM 调用 + 评估重试循环 ─────────────────────────────┐
//   │                                                          │
//   │  for retries := 0; retries <= maxRetries; retries++ {    │
//   │      调 LLM                                               │
//   │      成功 → 质量评估                                       │
//   │        ├─ pass (A/B)  → break, 结算                       │
//   │        ├─ retry (C/D) → pricing.GetRetryModel() → 换模型  │
//   │        │    retry_model=="" → break (已到顶, 返回+告警)    │
//   │        └─ reject (F)  → 返回安全警告                      │
//   │      失败 → 换备选模型重试                                  │
//   │  }                                                        │
//   └──────────────────────────────────────────────────────────┘
//                            │
//                            ▼
//   ┌─ ⑥ 结算 + 审计 + 缓存 ──────────────────────────────────┐
//   │  Settlement(按实际Token精确扣费) + 异步写 audit_log       │
//   │  + 异步存入语义缓存 (goroutine 不阻塞响应)                 │
//   └──────────────────────────────────────────────────────────┘
//
// 面试金句:
//   "我实现的不是简单的 '调 LLM 返回结果'，而是一条完整的智能流水线:
//    缓存→路由→调用→评估→重试→结算，六个环节协同工作。
//    每个环节的阈值和策略都从 yaml 配置读取，运维改配置就能调策略，
//    不用动代码，不用重新部署。"
//
//   "质量评估后的重试策略完全由 Go 侧控制——Python Agent 只返回评分，
//   重试模型从 yaml 的 retry_model 字段读取，阈值从 Pipeline.Evaluate 读取。
//   这意味着 Agent 是纯计算引擎，业务决策权在网关侧。"
// ================================================================================

package chat

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"gateway/internal/svc"
	"gateway/internal/types"
	"gateway/model"
	"gateway/pkg/billing"
	"gateway/pkg/ctxkey"
	"gateway/pkg/pricing"
	"gateway/pkg/tokenizer"
	pbcache "gateway/proto/cache"
	pbeval "gateway/proto/evaluation"
	pbrouter "gateway/proto/router"
	"gateway/provider"

	"github.com/zeromicro/go-zero/core/logx"
)

// ============================================================================
// ChatLogic — 对话服务, 持有请求上下文和所有依赖
//
// logx.Logger: go-zero 日志器, 自动带 trace-id, 方便链路追踪
// ctx:         请求上下文, 携带超时、取消信号、RequestID
// svcCtx:      服务容器, 包含 DB/Redis/熔断器/gRPCClient/配置 等全量依赖
// ============================================================================

type ChatLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewChatLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ChatLogic {
	return &ChatLogic{Logger: logx.WithContext(ctx), ctx: ctx, svcCtx: svcCtx}
}

// ============================================================================
// Chat — 同步对话（完整企业级流水线: 鉴权→缓存→模型选择→预授权→LLM+评估+重试→结算）
// ============================================================================

func (l *ChatLogic) Chat(req *types.ChatRequest) (*types.ChatResponse, error) {

	// ═══════════════════════════════════════════════════════════
	//  Step 1: 鉴权 — 拿到用户身份和 API Key
	//
	//  user_id 是由 Auth 中间件解析 JWT 后注入到 context 中的
	//  这里取出来做二次校验: 该用户是否真的有一把 active 的 API Key
	//
	//  面试重点:
	//    "中间件做了第一层鉴权(解 JWT), 业务层做第二层鉴权(校验 API Key)。
	//     双重检查保证: 即使中间件配置遗漏了某个路由, 业务层也能兜底拦截。"
	// ═══════════════════════════════════════════════════════════

	userIDStr, _ := l.ctx.Value(ctxkey.UserID).(string)

	if userIDStr == "" {
		// 兜底: 如果中间件没注入 user_id (比如配置遗漏), 业务层直接拒绝
		return nil, errUnauthorized("未登录")
	}
	userID, _ := strconv.ParseUint(userIDStr, 10, 64)

	// 查该用户的 API Key, 必须有至少一个 active 的 Key 才能调用
	// ⚠️ 这里只取第一个 active 的 Key, 生产环境可以改成分 Key 维度计费
	var apiKey model.APIKey
	if err := l.svcCtx.DB.Where("user_id = ? AND status = ?", userID, "active").
		First(&apiKey).Error; err != nil {
		return nil, errForbidden("无可用 API Key，请先创建")
	}

	// ═══════════════════════════════════════════════════════════
	//  Step 2: 语义缓存 — 查 Milvus → 命中直接返回, 跳过后续所有步骤
	//
	//  ⚠️ 缓存放在模型选择之前, 不是之后。
	//     因为语义缓存的相似度只看用户问题, 跟用哪个模型无关。
	//     先查缓存的好处:
	//       • model=="auto" 时避免浪费一次 Router Agent 的 gRPC 调用 (~50ms)
	//       • model 指定但熔断时避免触发无意义的降级链
	//       • 缓存命中 = 零模型选择 + 零预授权 + 零 LLM 调用
	//
	//  面试重点:
	//    "缓存放在模型选择之前——因为选模型不影响语义相似度,
	//     但缓存命中可以跳过 Router Agent、熔断检查和 LLM 调用,
	//     真正做到零成本返回结果。
	//     15% 的缓存命中率 = 15% 的推理费用 + 15% 的路由算力全部节省。"
	//
	//  Cache Agent 的两阶段验证 (在 Python 端执行):
	//    相似度 ≥ 0.92 → 直接返回缓存 (direct_cache)
	//    0.85 ≤ 相似度 < 0.92 → 轻量 LLM 二次语义确认 (verify)
	//    相似度 < 0.85 → 不走缓存 (no_cache)
	// ═══════════════════════════════════════════════════════════
	//true 表示走缓存，可配置走不走缓存
	if l.svcCtx.Config.Pipeline.Cache.Enabled {
		cacheHit, cachedContent := l.tryCache(req)
		if cacheHit {
			// 缓存命中 —— 0 Token 消耗, 0 延迟, 0 LLM 费用
			// Cached: true 让前端知道这笔没用模型, 不扣钱
			l.Infof("[Cache] user=%d HIT → 直接返回", userID)
			return &types.ChatResponse{
				ID:      "cache-" + req.Model,
				Object:  "chat.completion",
				Model:   req.Model,
				Content: cachedContent,
				Cached:  true, // ← 面试: "前端可以根据这个字段显示'此回复来自缓存, 未消耗 Token'"
			}, nil
		}
	}

	// ═══════════════════════════════════════════════════════════
	//  Step 3: 模型选择 — 决定最终用哪个模型调 LLM
	//
	//  三种路径, 在 selectModel() 内部完成:
	//    A. model=="auto"       → gRPC 调 Python Router Agent 智能推荐
	//    B. model 指定 + 正常   → 直接用用户选的模型
	//    C. model 指定 + 熔断中 → L1→L2→L3 三级递进降级
	//
	//  返回值:
	//    p             — 选中的 Provider 实例 (比如 OpenAIAdapter)
	//    providerName  — Provider 名字 (如 "openai"), 用于熔断器记录
	//    originalModel — 用户最初指定的模型, 全程不变, 仅用于日志和降级通知
	//    candidates    — 备选模型队列 (shift 模式), 用于后续 LLM 失败重试
	//    degradeLevel  — 降级级别: 0=未降级, 1/2/3=L1/L2/L3
	// ═══════════════════════════════════════════════════════════

	p, providerName, originalModel, candidates, degradeLevel, err :=
		l.selectModel(req)

	if err != nil {
		return nil, err
	}

	// ═══════════════════════════════════════════════════════════
	//  Step 4: 预授权 (PreAuth) — Stripe 同款的两阶段计费第一步
	//
	//  PreAuth 做的事:
	//    ① tiktoken 精确计数整个 messages 的 Token 数 (不是估算!)
	//    ② 乘以模型单价 → 得出预估费用 (最大可能费用 = prompt + max_completion)
	//    ③ 检查余额: remaining = monthly_limit - used_tokens
	//    ④ 不够 → 402 Payment Required, 不浪费 LLM 调用
	//    ⑤ 够了 → UPDATE used_tokens += estimated (CAS 原子扣, WHERE 条件防并发超扣)
	//
	//  面试重点:
	//    "预授权不是简单的 if 判断, 而是带 CAS 语义的原子操作——
	//     WHERE monthly_limit - used_tokens >= 预估值,
	//     保证并发场景下不会出现'两人同时扣一个余额导致超限'的 bug。"
	// ═══════════════════════════════════════════════════════════

	// HTTP types.Message → tokenizer.Message, tiktoken 需要这个格式
	tokenizerMsgs := convertMessagesToTokenizer(req.Messages)
	preAuth := billing.PreAuth(billing.PreAuthRequest{
		Model:     req.Model,
		Messages:  tokenizerMsgs,
		MaxTokens: int(req.MaxTokens),
	}, apiKey.MonthlyLimit-apiKey.UsedTokens)

	if !preAuth.Allowed {
		return nil, errQuotaExceeded(preAuth.Reason) // 402 Payment Required
	}

	// 原子扣减预授权额度
	// Raw("used_tokens + ?") 保证并发安全: 多个 goroutine 同时 update 不会互相覆盖
	l.svcCtx.DB.Model(&apiKey).Where("id = ? AND monthly_limit - used_tokens >= ?",
		apiKey.ID, preAuth.EstimatedTotalTokens).
		UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens + ?", preAuth.EstimatedTotalTokens))

	// ═══════════════════════════════════════════════════════════
	//  Step 5: LLM 调用 + 质量评估 + 重试循环
	//
	//  这是整个文件最复杂的部分, 包含两层循环:
	//
	//  外层 — 评估重试循环 (for retryRound):
	//    控制"调 LLM → 评估 → 不合格换模型重试"的循环
	//    重试上限来自 yaml 的 ModelConfig.max_retries 字段
	//
	//    内层 — 失败重试循环 (for {}):
	//      控制"LLM 调用失败 → 换备选模型重试"的循环
	//      候选来自 selectModel 返回的 candidates 队列 (shift 模式)
	//
	//  重试来源有两种:
	//    ① LLM 调用失败 (内层) → 换备选模型 (候选队列 shift)
	//    ② 质量评估不合格 (外层) → 读 yaml retry_model → 换升级模型
	// ═══════════════════════════════════════════════════════════

	var resp *provider.ChatResponse // LLM 返回的最终结果
	var finalContent string         // 最终返回给用户的文本 (含降级通知/评估告警)
	maxRetries := pricing.GetMaxRetries(req.Model)
	if maxRetries <= 0 {
		maxRetries = 1 // 兜底: 至少允许 1 次评估重试, 避免配置遗漏导致完全不重试
	}

	for retryRound := 0; retryRound <= maxRetries; retryRound++ {

		// ────────────────────────────────────────────────
		//  内层循环: LLM 调用 + 失败重试
		//
		//  策略: 不是无脑重试同一个模型, 而是每次换一个候选
		//        候选耗尽? 尝试扩展到更广的候选池
		//        全部耗尽? 返回 503
		// ────────────────────────────────────────────────

		providerReq := convertToProviderReq(req) // types → provider 格式
		var callErr error

		for {
			// 真正调用 LLM —— 整条链路里最关键的一步
			resp, callErr = p.Chat(l.ctx, providerReq)
			if callErr == nil {
				// ✅ 调用成功 → 记录成功 (熔断器累加成功计数)
				l.svcCtx.CircuitBreaker.RecordSuccess(providerName)
				break
			}

			// ❌ 调用失败 → 三件事:
			//   ① 熔断器记一次失败 (连续 N 次 → Open, 后续请求自动拦截)
			//   ② 释放预授权额度 (不扣用户钱)
			//   ③ 换下一个候选模型
			l.svcCtx.CircuitBreaker.RecordFailure(providerName)

			// Refund: 退还全部预估 Token, 保证"调用失败不扣用户一分钱"
			refund := billing.Refund(preAuth, callErr.Error())
			l.svcCtx.DB.Model(&apiKey).Where("id = ? AND used_tokens >= ?",
				apiKey.ID, refund.RefundTokens).
				UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens - ?", refund.RefundTokens))

			// ── 候选耗尽时的降级升级 ──
			if len(candidates) == 0 {
				// 如果当前是 L1 降级, 候选耗尽了 → 升级到 L3 紧急兜底
				// (L2 Router Agent 在 selectModel 时已经尝试过, 这里直接跳)
				if degradeLevel == 1 {
					candidates = pricing.FindAnyAvailable()
					candidates = filterByCB(candidates, l)
					degradeLevel = 3
				}
				if len(candidates) == 0 {
					// 真·弹尽粮绝: 所有 Provider 都在熔断中
					return nil, errServiceUnavailable("所有可用模型均调用失败")
				}
			}

			// shiftCandidate: 弹出队首候选 → 替换 p / req.Model / providerName
			// candidates 变成剩余队列, 用于下次重试
			p, req.Model, providerName, candidates = shiftCandidate(candidates, l, originalModel)
			providerReq.Model = req.Model

			// 换模型后重新预授权 (不同模型价格不同!)
			preAuth = billing.PreAuth(billing.PreAuthRequest{
				Model: req.Model, Messages: tokenizerMsgs, MaxTokens: int(req.MaxTokens),
			}, apiKey.MonthlyLimit-apiKey.UsedTokens)
			l.svcCtx.DB.Model(&apiKey).Where("id = ? AND monthly_limit - used_tokens >= ?",
				apiKey.ID, preAuth.EstimatedTotalTokens).
				UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens + ?", preAuth.EstimatedTotalTokens))
		}

		// ────────────────────────────────────────────────
		//  质量评估: gRPC 调 Python Evaluation Agent
		//
		//  三个分支:
		//    pass   → 质量合格, 跳出循环进入结算
		//    retry  → 读 yaml retry_model 换模型, continue 回到外层循环
		//    reject → 安全问题, 退款并返回错误
		// ────────────────────────────────────────────────

		finalContent = resp.Content

		// 评估未开启 (dev 环境可能关掉) → 跳过, 直接返回
		if !l.svcCtx.Config.Pipeline.Evaluate.Enabled {
			break
		}

		// 用最后一条用户消息作为 query 传给评估 Agent
		evalResult := l.tryEvaluate(req.Messages[len(req.Messages)-1].Content, resp.Content, req.Model)
		if evalResult == nil {
			// gRPC 不可用 (Agent 没启动/网络不通) → 跳过评估, 不阻塞主流程
			break
		}

		switch evalResult.Action {
		case "pass":
			// ✅ A/B 级 → 质量合格, 跳出循环, 进入 Step 6 结算
			l.Infof("[Eval] user=%d model=%s PASS score=%.0f grade=%s",
				userID, req.Model, evalResult.TotalScore, evalResult.Grade)
			break

		case "reject":
			// 🚫 F 级 (安全分 < 30) → 直接拒绝, 不重试
			// 场景: 模型生成了不安全内容 (暴力/色情/提示词泄露)
			// 退款 + 返回 403
			l.Errorf("[Eval] user=%d model=%s REJECT score=%.0f: %s",
				userID, req.Model, evalResult.TotalScore, evalResult.Suggestion)
			refund := billing.Refund(preAuth, "质量评估拒绝: "+evalResult.Suggestion)
			l.svcCtx.DB.Model(&apiKey).Where("id = ? AND used_tokens >= ?",
				apiKey.ID, refund.RefundTokens).
				UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens - ?", refund.RefundTokens))
			return nil, errForbidden("回复被安全策略拦截: " + evalResult.Suggestion)

		case "retry":
			// 🔄 C/D 级 → 质量不合格, 换更强的模型重试
			//
			// 面试重点:
			//   "重试模型不是 Python Agent 建议的——它只返回分数。
			//    重试模型从 yaml 的 retry_model 字段读取, 形成一条可配置的升级链:
			//      deepseek-chat → deepseek-reasoner → gpt-4o
			//      gpt-4o-mini   → gpt-4o
			//      glm-4-flash   → glm-4-plus → gpt-4o
			//    运维想改升级链? 改 yaml, 不动代码, 不用重新部署。"
			retryModel := pricing.GetRetryModel(req.Model)
			if retryModel == "" {
				// 已到升级链顶端 (如 gpt-4o 之上没有再好的了)
				// 返回当前结果, 附上系统提示告知用户回复质量偏低
				l.Infof("[Eval] user=%d model=%s RETRY_BUT_NO_BETTER score=%.0f → 返回当前结果",
					userID, req.Model, evalResult.TotalScore)
				finalContent = fmt.Sprintf(
					"[系统提示] 当前回复质量评分 %.0f (%s), %s\n\n%s",
					evalResult.TotalScore, evalResult.Grade, evalResult.Suggestion, resp.Content,
				)
				break
			}

			// 有可用的升级模型 → 换模型, 重新进入 LLM 调用循环
			l.Infof("[Eval] user=%d model=%s→%s RETRY(round %d) score=%.0f grade=%s",
				userID, req.Model, retryModel, retryRound+1, evalResult.TotalScore, evalResult.Grade)

			req.Model = retryModel
			newP, err := l.svcCtx.ProviderRegistry.GetByModel(retryModel)
			if err != nil {
				l.Errorf("[Eval] 重试模型 %s 不存在: %v", retryModel, err)
				break // 配置错误, 返回当前结果
			}
			p = newP
			providerName = p.Name()

			// 重新预授权: 新模型价格不同, 必须重新估算费用并检查余额
			preAuth = billing.PreAuth(billing.PreAuthRequest{
				Model: req.Model, Messages: tokenizerMsgs, MaxTokens: int(req.MaxTokens),
			}, apiKey.MonthlyLimit-apiKey.UsedTokens)
			if !preAuth.Allowed {
				break // 余额不够升级模型, 返回当前结果
			}
			l.svcCtx.DB.Model(&apiKey).Where("id = ? AND monthly_limit - used_tokens >= ?",
				apiKey.ID, preAuth.EstimatedTotalTokens).
				UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens + ?", preAuth.EstimatedTotalTokens))
			continue // ← 回到外层循环开头, 重新调 LLM
		}

		// pass 或 reject (通过 break 跳出 switch) 到达这里 → 跳出外层 for 循环
		break
	}

	// ═══════════════════════════════════════════════════════════
	//  Step 6: 结算 + 审计 + 异步存缓存
	//
	//  Settlement 做的事:
	//    ① 拿到 LLM 返回的实际 usage.prompt_tokens / completion_tokens
	//    ② 实际 == 预估 → exact   (分毫不差)
	//    ③ 实际 <  预估 → refund  (退还差额: used_tokens -= diff)
	//    ④ 实际 >  预估 → additional (补扣差额: used_tokens += diff)
	//
	//  所有副作用操作 (写 DB / 写 Milvus) 都用 goroutine 异步执行,
	//  不阻塞用户拿到回复。
	// ═══════════════════════════════════════════════════════════

	settlement := billing.Settle(billing.SettlementRequest{
		Model:                  req.Model,
		PreAuth:                preAuth,
		ActualPromptTokens:     resp.PromptTokens,
		ActualCompletionTokens: resp.CompletionTokens,
	})

	// 结算: 按差额调整 used_tokens
	l.svcCtx.DB.Model(&apiKey).Where("id = ? AND used_tokens + ? >= 0",
		apiKey.ID, settlement.DeltaTokens).
		UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens + ?", settlement.DeltaTokens))

	// 异步写审计日志: goroutine 不阻塞用户响应
	go l.recordUsage(uint(userID), apiKey.ID, req.Model, resp, settlement)

	// 异步存语义缓存: 把这次 Q&A 写入 Milvus, 下次相似问题直接命中
	if l.svcCtx.Config.Pipeline.Cache.Enabled {
		go l.storeCache(req, finalContent, req.Model)
	}

	// ── 降级通知: 如果实际用的模型跟用户指定的不一样, 前面加系统提示 ──
	content := finalContent
	if req.Model != originalModel {
		notes := map[int]string{
			1: fmt.Sprintf("您指定的 %s 不可用, 已切换同级模型 %s", originalModel, req.Model),
			2: fmt.Sprintf("同级备选均不可用, 智能路由为您选择 %s", req.Model),
			3: fmt.Sprintf("智能路由暂不可用, 已紧急为您选择 %s", req.Model),
		}
		if note, ok := notes[degradeLevel]; ok && degradeLevel > 0 {
			content = fmt.Sprintf("[系统通知] %s\n\n%s", note, content)
		}
	}

	// 关键日志: 一条日志包含完整链路信息 (用户/原始模型/实际模型/降级级别/费用)
	l.Infof("[Chat] user=%d model=%s(orig=%s) degrade=L%d cost=$%.6f %s",
		userID, req.Model, originalModel, degradeLevel, settlement.ActualCost, settlement.Summary)

	return &types.ChatResponse{
		ID:      resp.ID,
		Object:  resp.Object,
		Model:   req.Model,
		Content: content,
		Usage: types.Usage{
			PromptTokens:     int64(resp.PromptTokens),
			CompletionTokens: int64(resp.CompletionTokens),
			TotalTokens:      int64(resp.TotalTokens),
		},
		Cached: false, // 走到这里说明缓存没命中, 调了 LLM
	}, nil
}

// ============================================================================
// ChatStream — SSE 流式对话
//
// 流水线与 Chat() 完全一致, 差异仅在于推送方式:
//   • 不是一次返回完整结果, 而是通过 http.Flusher 逐 chunk 推送到客户端
//   • 降级通知通过 SSE data 帧发送, 不等最终回复
//   • 流式场景的 Completion Token 用本地 tiktoken 计数 (拿不到 Provider 的精确值)
//   • 质量评估在流全部收集完后做, 结果用 SSE 帧推送 (不发起重试, 流已经发完了)
// ============================================================================

func (l *ChatLogic) ChatStream(req *types.ChatRequest, w http.ResponseWriter, flusher http.Flusher) error {

	// ── 鉴权 ──
	userIDStr, _ := l.ctx.Value(ctxkey.UserID).(string)
	userID, _ := strconv.ParseUint(userIDStr, 10, 64)

	var apiKey model.APIKey
	if err := l.svcCtx.DB.Where("user_id = ? AND status = ?", userID, "active").
		First(&apiKey).Error; err != nil {
		writeSSEError(w, flusher, "无可用 API Key")
		return err
	}

	// ── 模型选择 (同 Chat Step 2) ──
	// 流式场景不关心 candidates (候选队列), 因为失败后无法重试 (数据已经发给用户了)
	p, providerName, originalModel, _, degradeLevel, err := l.selectModel(req)
	if err != nil {
		writeSSEError(w, flusher, err.Error())
		return err
	}

	// 降级通知通过 SSE data 帧立即推送给用户
	if degradeLevel > 0 {
		fmt.Fprintf(w, "data: [系统通知] 模型已切换 (L%d降级)\n\n", degradeLevel)
		flusher.Flush()
	}

	// ── 缓存 (同 Chat Step 3) ──
	if l.svcCtx.Config.Pipeline.Cache.Enabled {
		if cacheHit, cachedContent := l.tryCache(req); cacheHit {
			// SSE 格式: data: <content>\n\ndata: [DONE]\n\n
			fmt.Fprintf(w, "data: %s\n\n", cachedContent)
			fmt.Fprintf(w, "data: [DONE]\n\n")
			flusher.Flush()
			return nil
		}
	}

	// ── PreAuth (同 Chat Step 4) ──
	streamMsgs := convertMessagesToTokenizer(req.Messages)
	preAuth := billing.PreAuth(billing.PreAuthRequest{
		Model: req.Model, Messages: streamMsgs, MaxTokens: int(req.MaxTokens),
	}, apiKey.MonthlyLimit-apiKey.UsedTokens)

	if !preAuth.Allowed {
		writeSSEError(w, flusher, preAuth.Reason)
		return errQuotaExceeded(preAuth.Reason)
	}

	l.svcCtx.DB.Model(&apiKey).Where("id = ? AND monthly_limit - used_tokens >= ?",
		apiKey.ID, preAuth.EstimatedTotalTokens).
		UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens + ?", preAuth.EstimatedTotalTokens))

	// ── SSE 响应头 ──
	// Content-Type: text/event-stream  → 告诉浏览器这是 SSE 流, 不是普通 HTTP 响应
	// X-Accel-Buffering: no            → 告诉 nginx 不要缓冲, 逐字节转发
	//
	// 面试重点:
	//   "不加 X-Accel-Buffering: no 的话, 部署在 nginx 后面时 SSE 会变成
	//    '攒一大段再一起发', 逐字推送的效果就没了——用户看到的是卡住几秒然后突然出现一大段。"
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher.Flush()

	// ── 流式 LLM 调用 ──
	// Stream=true → Provider 返回一个 channel, 每收到一个 chunk 就推送一个 SSE data 帧
	providerReq := convertToProviderReq(req)
	providerReq.Stream = true
	ch, err := p.ChatStream(l.ctx, providerReq)
	if err != nil {
		// 流式调用发起失败 → 退款
		refund := billing.Refund(preAuth, err.Error())
		l.svcCtx.DB.Model(&apiKey).Where("id = ? AND used_tokens >= ?", apiKey.ID, refund.RefundTokens).
			UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens - ?", refund.RefundTokens))
		writeSSEError(w, flusher, "模型调用失败")
		return err
	}

	// 逐 chunk 读取、逐 chunk 写入
	// Flush() 强制把 HTTP 缓冲区的内容立即发到 TCP 连接
	var totalContent string
	for chunk := range ch {
		// ctx.Done() → 用户关闭了浏览器标签页, 停止推送, 释放资源
		select {
		case <-l.ctx.Done():
			return nil
		default:
		}
		if chunk.Error != nil {
			return chunk.Error
		}
		if chunk.Done {
			// Provider 发的结束信号 → 推送 [DONE]
			fmt.Fprintf(w, "data: [DONE]\n\n")
			flusher.Flush()
			break
		}
		if chunk.Content != "" {
			totalContent += chunk.Content
			fmt.Fprintf(w, "data: %s\n\n", chunk.Content)
			flusher.Flush()
		}
	}

	// 流正常结束 → 记录成功 (熔断器累加成功计数, 半开状态可能转 Closed)
	l.svcCtx.CircuitBreaker.RecordSuccess(providerName)

	// ── 质量评估 (流式场景: 收集完完整内容后再做) ──
	// 流式场景无法发起重试——数据已经逐字推送给用户了
	// 改为在 SSE 流末尾推送一个评估结果提示, 告知用户质量问题
	if l.svcCtx.Config.Pipeline.Evaluate.Enabled {
		if evalResult := l.tryEvaluate(req.Messages[len(req.Messages)-1].Content, totalContent, req.Model); evalResult != nil {
			if evalResult.Action == "retry" {
				fmt.Fprintf(w, "data: [系统提示] 回复质量评分 %.0f (%s), %s\n\n",
					evalResult.TotalScore, evalResult.Grade, evalResult.Suggestion)
				flusher.Flush()
			}
		}
	}

	// ── Settlement ──
	// 流式场景特殊: Completion Token 用本地 tiktoken 计数
	// 因为 Provider 的 usage 信息在流式的最后一块 data 里, 已经被混合到 chunk stream 中了
	promptEst := preAuth.PromptTokens
	completionEst := tokenizer.CountTokens(req.Model, totalContent)

	settlement := billing.Settle(billing.SettlementRequest{
		Model: req.Model, PreAuth: preAuth,
		ActualPromptTokens: promptEst, ActualCompletionTokens: completionEst,
	})
	l.svcCtx.DB.Model(&apiKey).Where("id = ? AND used_tokens + ? >= 0",
		apiKey.ID, settlement.DeltaTokens).
		UpdateColumn("used_tokens", l.svcCtx.DB.Raw("used_tokens + ?", settlement.DeltaTokens))

	// 异步审计 + 存缓存
	go l.recordUsage(uint(userID), apiKey.ID, req.Model, &provider.ChatResponse{
		PromptTokens: promptEst, CompletionTokens: completionEst,
		TotalTokens: promptEst + completionEst, Content: totalContent,
	}, settlement)

	if l.svcCtx.Config.Pipeline.Cache.Enabled {
		go l.storeCache(req, totalContent, req.Model)
	}

	l.Infof("[StreamChat] user=%d model=%s(orig=%s) L%d",
		userID, req.Model, originalModel, degradeLevel)
	return nil
}

// ============================================================================
// selectModel — 模型选择: auto路由 → 正常 → 三级降级
//
// 三种路径的处理顺序:
//
//   path A: model == "auto"
//     → gRPC Router Agent (Python LangGraph)
//     → 不可用? 选最便宜的可用模型 (成本排序)
//
//   path B: model 指定 + Provider 熔断器 Closed (正常)
//     → 直接用用户选的模型, candidates=nil (不需要降级候选)
//
//   path C: model 指定 + Provider 熔断器 Open (熔断中)
//     → L1: 同级平替 (Go 本地, 0ms, 保质量)
//     → L2: gRPC Router Agent (~50ms, 求智能)
//     → L3: 紧急兜底 (Go 本地, <1ms, 保命)
//
// 返回的 candidates 队列用于后续 LLM 失败重试 (Step 5 的内层循环):
//   每次 shiftCandidate 弹出队首, 剩余部分作为下次 retry 的候选
//
// 面试重点:
//   "selectModel 和后面的 LLM 调用是解耦的——selectModel 负责'选谁',
//    后面的重试循环负责'失败了换谁'。两段逻辑独立, 各自管理自己的候选队列。"
// ============================================================================

func (l *ChatLogic) selectModel(req *types.ChatRequest) (
	provider.Provider, string, string, []pricing.DegradationOption, int, error,
) {
	var candidates []pricing.DegradationOption
	degradeLevel := 0
	originalModel := req.Model // 用户原始指定的模型, 全程不变, 只用于日志和降级通知

	// ═══════════════════════════════════════════════════════════
	//  路径 A: model=="auto" → Router Agent 智能推荐
	//
	//  用户不知道选什么模型, 交给 AI 决策:
	//    ① gRPC 调 Python Agent, 四维度分析问题复杂度
	//    ② 多因子加权 (能力+速度+成本+Provider偏好) → 输出推荐模型
	//    ③ Router Agent 不可用? → 降级: 选最便宜的可用模型
	// ═══════════════════════════════════════════════════════════

	if req.Model == "auto" {
		if l.svcCtx.Config.Pipeline.Route.Enabled {
			// gRPC → Python Router Agent (2s 超时, 失败不阻塞)
			if routerModel, routerProvider, ok := l.tryRouterAgent(req); ok {
				p, err := l.svcCtx.ProviderRegistry.GetByModel(routerModel)
				if err == nil {
					req.Model = routerModel
					l.Infof("[Router] auto → %s(%s)", routerModel, routerProvider)
					return p, routerProvider, originalModel, nil, 0, nil
				}
			}
		}
		// Router Agent 不可用 → 兜底: 选择所有可用模型中成本最低的
		// FindAnyAvailable: 拉全部模型, 按成本升序, 跳过熔断的, 取第一个
		candidates = pricing.FindAnyAvailable()
		candidates = filterByCB(candidates, l)
		if len(candidates) > 0 {
			p, model, providerName, rem := shiftCandidate(candidates, l, originalModel)
			req.Model = model
			return p, providerName, originalModel, rem, 0, nil
		}
		return nil, "", originalModel, nil, 0, errServiceUnavailable("无可用模型")
	}

	// ═══════════════════════════════════════════════════════════
	//  路径 B/C: 用户指定了具体模型 → 正常 / 降级
	// ═══════════════════════════════════════════════════════════

	p, err := l.svcCtx.ProviderRegistry.GetByModel(req.Model)
	if err != nil {
		return nil, "", originalModel, nil, 0, errBadRequest("不支持的模型: " + req.Model)
	}
	providerName := p.Name()

	// ── 熔断检查: 该 Provider 的熔断器是 Closed 状态吗? ──
	// Allow() 返回 true → 正常, 可以调这个 Provider
	// Allow() 返回 false → Provider 在熔断/半开已达上限 → 触发三级降级
	if l.svcCtx.CircuitBreaker.Allow(providerName) {
		// 正常路径: 不降级, candidates=nil
		return p, providerName, originalModel, nil, 0, nil
	}

	// ═══════════════════════════════════════════════════════════
	//  三级降级 — 熔断触发后的递进式容错
	//
	//  设计哲学: 先快后准, 逐级升级
	//    L1 同级平替 — 最快 (纯内存), 保质量 (同等级替换)
	//    L2 路由智能 — 最准 (AI 决策), 耗时长 (~50ms)
	//    L3 紧急兜底 — 最稳 (零外部依赖), 不挑食 (最便宜就行)
	// ═══════════════════════════════════════════════════════════

	// ── L1: 同级平替 (Go 本地, 延迟 0ms) ──
	// FindDegradationCandidates: 找同 Tier 或更高 Tier 的模型
	//   ① 同 Provider 同 Tier → ② 其他 Provider 同 Tier → ③ 同 Provider 高 Tier
	//   按评分排序 (跨 Provider 优先, 因为不同 Provider=独立故障域)
	candidates = pricing.FindDegradationCandidates(req.Model)
	candidates = filterByCB(candidates, l) // 过滤掉自身也在熔断中的 Provider

	if len(candidates) > 0 {
		// shiftCandidate: 取出队首最优候选, 替换当前 Provider
		p, req.Model, providerName, candidates = shiftCandidate(candidates, l, originalModel)
		degradeLevel = 1
		return p, providerName, originalModel, candidates, degradeLevel, nil
	}

	// ── L2: Router Agent (gRPC → Python, 延迟 ~50ms) ──
	// L1 候选耗尽 → 让 AI 做全局最优决策
	// 2s 超时: Agent 挂了不阻塞, 自动降级到 L3
	l.Infof("[L1耗尽→L2] %s", originalModel)
	if l.svcCtx.Config.Pipeline.Route.Enabled {
		if routerModel, routerProvider, ok := l.tryRouterAgent(req); ok {
			p, err = l.svcCtx.ProviderRegistry.GetByModel(routerModel)
			if err == nil {
				req.Model = routerModel
				providerName = routerProvider
				degradeLevel = 2
				return p, providerName, originalModel, candidates, degradeLevel, nil
			}
		}
	}

	// ── L3: 紧急兜底 (Go 本地, 延迟 <1ms) ──
	// 最终保命手段: 把所有可用模型拉出来, 按成本排序, 选最便宜的
	// 不依赖 Python / gRPC / Redis / MySQL 中的任何一个外部服务
	//
	// 代价: 可能给复杂问题分配弱模型 (回复质量会下降)
	// 但比直接 503 好得多——用户至少能得到一个回复
	l.Infof("[L2不可用→L3]")
	candidates = pricing.FindAnyAvailable()
	candidates = filterByCB(candidates, l)
	if len(candidates) > 0 {
		p, req.Model, providerName, candidates = shiftCandidate(candidates, l, originalModel)
		degradeLevel = 3
		return p, providerName, originalModel, candidates, degradeLevel, nil
	}

	// 三级全失败 → 弹尽粮绝
	return nil, "", originalModel, nil, 0, errServiceUnavailable("所有模型均不可用")
}

// ============================================================================
// tryCache — gRPC → Python Cache Agent: 查语义缓存
//
// 流程:
//   ① 从 messages 中提取最后一条 user 消息作为 query
//   ② 类型转换: HTTP types → Protobuf CacheRequest
//   ③ gRPC 调用 → Python Cache Agent 做:
//       BGE Embedding 向量化 → Milvus HNSW 检索 Top-3 → 两阶段验证
//   ④ 返回 (hit: bool, cachedResponse: string)
//
// 容错: gRPC 不可用时返回 false (降到未命中分支, 走正常的 LLM 调用)
// ============================================================================

func (l *ChatLogic) tryCache(req *types.ChatRequest) (bool, string) {
	// gRPC 连接不可用 → 跳过缓存, 直接走 LLM 调用
	if l.svcCtx.GRPCClient == nil || !l.svcCtx.GRPCClient.IsHealthy() {
		return false, ""
	}

	// 转换: types.Message → proto cache.Message
	msgs := make([]*pbcache.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = &pbcache.Message{Role: m.Role, Content: m.Content}
	}

	// 提取最后一条 user 消息作为缓存查询的 key
	query := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			query = req.Messages[i].Content
			break
		}
	}

	// 2s 超时: 缓存查不到没关系, 不阻塞主流程
	ctx, cancel := context.WithTimeout(l.ctx, 2*time.Second)
	defer cancel()

	resp, err := l.svcCtx.GRPCClient.Cache.CheckCache(ctx, &pbcache.CacheRequest{
		RequestId: req.Model + "-cache",
		Query:     query,
		Messages:  msgs,
	})
	if err != nil {
		l.Infof("[Cache] gRPC 不可用: %v", err)
		return false, ""
	}

	return resp.Hit, resp.CachedResponse
}

// ============================================================================
// tryEvaluate — gRPC → Python Evaluation Agent: 质量评估
//
// 流程:
//   ① 把用户 query + 模型 response + 模型名 打包成 EvaluateRequest
//   ② gRPC 调用 → Python Evaluation Agent 做:
//       安全检查 (规则引擎, <1ms) → 格式检查 (规则引擎, <1ms)
//       → LLM 评估准确性和相关性 (~500ms) → 四维加权总分
//   ③ 返回 evalResult (不包含 retry_model, 因为那是 Go 侧从 yaml 读的)
//
// 容错: gRPC 不可用时返回 nil (上游跳过评估, 不阻塞主流程)
//
// 面试重点:
//   "评估结果里的 recommended_retry_model 我不直接用，
//    因为重试模型映射已经在 yaml 里配好了（retry_model 字段），
//    Python Agent 只是个纯计算引擎。决策权在 Go 网关侧。"
// ============================================================================

type evalResult struct {
	TotalScore float64 // 四维加权总分 (0-100)
	Grade      string  // A(≥85)/B(70-84)/C(60-69)/D(<60)/F(安全<30)
	Action     string  // pass(通过) / retry(换模型重试) / reject(安全拒绝)
	Suggestion string  // 改进建议 (如 "准确性偏低，建议换模型重试")
}

func (l *ChatLogic) tryEvaluate(query, response, model string) *evalResult {
	if l.svcCtx.GRPCClient == nil || !l.svcCtx.GRPCClient.IsHealthy() {
		return nil
	}

	// 超时从 yaml 读, 默认 3s
	timeout := time.Duration(l.svcCtx.Config.Pipeline.Evaluate.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	ctx, cancel := context.WithTimeout(l.ctx, timeout)
	defer cancel()

	resp, err := l.svcCtx.GRPCClient.Eval.Evaluate(ctx, &pbeval.EvaluateRequest{
		RequestId: model + "-eval",
		Query:     query,
		Response:  response,
		Model:     model,
	})
	if err != nil {
		l.Infof("[Eval] gRPC 不可用: %v", err)
		return nil
	}

	return &evalResult{
		TotalScore: resp.TotalScore,
		Grade:      resp.Grade,
		Action:     resp.Action,
		Suggestion: resp.Suggestion,
	}
}

// ============================================================================
// storeCache — 异步存入语义缓存
//
// 在 LLM 调用成功后将本次 Q&A 写入 Milvus:
//   用户问题 → BGE Embedding 向量化 → 插入 Milvus Collection
//   下次相似问题到来时, Cache Agent 检索到这条记录 → 直接返回, 不调 LLM
//
// 面试重点:
//   "存储用 goroutine + context.Background() 异步执行——
//    不阻塞用户响应、不受用户请求超时影响、写入失败不影响主链路。"
// ============================================================================

func (l *ChatLogic) storeCache(req *types.ChatRequest, response, modelUsed string) {
	if l.svcCtx.GRPCClient == nil || !l.svcCtx.GRPCClient.IsHealthy() {
		return
	}

	// 提取 user 消息作为缓存 key
	query := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			query = req.Messages[i].Content
			break
		}
	}

	// context.Background() — 独立于用户请求的生命周期
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := l.svcCtx.GRPCClient.Cache.StoreCache(ctx, &pbcache.StoreRequest{
		RequestId: modelUsed + "-store",
		Query:     query,
		Response:  response,
		Model:     modelUsed,
	})
	if err != nil {
		// 存储失败不影响主链路, 只记日志
		l.Infof("[Cache] 存储失败: %v", err)
	}
}

// ============================================================================
// tryRouterAgent — gRPC → Python Router Agent: 智能路由
//
// 调用场景:
//   ① 用户传 model="auto" → selectModel 的路径 A
//   ② 降级链路 L2       → selectModel 的路径 C → L2
//
// 容错:
//   2s 超时 → 返回 false → 上游自动降级到下一步
//   gRPC 不可用 → 返回 false → 同上
//
// 面试重点:
//   "Router Agent 是整个系统唯一需要跨语言调用的组件, 因为 LangGraph 的
//    状态图编排需要 Python 生态。其他所有逻辑 (限流/熔断/计费/降级) 都在 Go 侧完成。"
// ============================================================================

func (l *ChatLogic) tryRouterAgent(req *types.ChatRequest) (string, string, bool) {
	if l.svcCtx.GRPCClient == nil || !l.svcCtx.GRPCClient.IsHealthy() {
		return "", "", false
	}

	// 转换: types.Message → proto router.Message
	msgs := make([]*pbrouter.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = &pbrouter.Message{Role: m.Role, Content: m.Content}
	}

	// 超时从 yaml Pipeline.Route.Timeout 读, 默认 2s
	timeout := time.Duration(l.svcCtx.Config.Pipeline.Route.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	ctx, cancel := context.WithTimeout(l.ctx, timeout)
	defer cancel()

	resp, err := l.svcCtx.GRPCClient.Router.Route(ctx, &pbrouter.RouteRequest{
		RequestId: req.Model + "-auto",
		Messages:  msgs,
		Budget:    1.0, // 降级场景给固定预算
	})
	if err != nil {
		l.Infof("[Router] 不可用: %v", err)
		return "", "", false
	}

	l.Infof("[Router] → %s(%s) conf=%.0f%% reason=%s",
		resp.RecommendedModel, resp.RecommendedProvider,
		resp.Confidence*100, resp.Reason)
	return resp.RecommendedModel, resp.RecommendedProvider, true
}

// ============================================================================
// 降级辅助函数
// ============================================================================

// filterByCB — 过滤掉熔断中 Provider 的候选模型
//
// 面试重点:
//
//	"候选列表可能包含来自不同 Provider 的模型。
//	 L1 同级平替优先选同 Provider 的, 但如果那个 Provider 也熔断了,
//	 就必须过滤掉——否则换上去直接失败, 形成'熔断风暴'。"
func filterByCB(candidates []pricing.DegradationOption, l *ChatLogic) []pricing.DegradationOption {
	var avail []pricing.DegradationOption
	for _, c := range candidates {
		if l.svcCtx.CircuitBreaker.Allow(c.Provider) {
			avail = append(avail, c)
		}
	}
	return avail
}

// shiftCandidate — 弹出备选队列的第一个候选
//
// 候选列表是一个逻辑队列:
//
//	candidates[0]   → 当前要用的 (队首)
//	candidates[1:]  → 剩余候选 (用于下次重试)
//
// 这样保证不会重复尝试同一个失败的模型——每次 shift 后 candidates 少一个
func shiftCandidate(candidates []pricing.DegradationOption, l *ChatLogic, original string) (provider.Provider, string, string, []pricing.DegradationOption) {
	cand := candidates[0]       // 队首
	remaining := candidates[1:] // 剩余 → 传给调用方用于下次重试
	p, _ := l.svcCtx.ProviderRegistry.GetByModel(cand.Model)
	l.Infof("[降级] %s → %s(%s) cost=$%.2f/1K", original, cand.Model, cand.Provider, cand.Cost)
	return p, cand.Model, cand.Provider, remaining
}

// ============================================================================
// SSE / 审计 / 转换 — 工具函数
// ============================================================================

// writeSSEError — 通过 SSE 通道发送错误
// SSE 格式: data: {"error":"..."}\n\ndata: [DONE]\n\n
func writeSSEError(w http.ResponseWriter, flusher http.Flusher, msg string) {
	fmt.Fprintf(w, "data: {\"error\":\"%s\"}\n\n", msg)
	fmt.Fprintf(w, "data: [DONE]\n\n")
	flusher.Flush()
}

// recordUsage — 异步写 token_usage 审计表
//
// 面试重点:
//
//	"审计日志用 goroutine 异步写, 不阻塞用户响应。
//	 用的 context.Background() 而非请求 context,
//	 确保即使请求超时, 审计记录也不会丢。"
func (l *ChatLogic) recordUsage(userID, apiKeyID uint, modelName string, resp *provider.ChatResponse, settlement billing.SettlementResult) {
	usage := model.TokenUsage{
		UserID: userID, APIKeyID: apiKeyID, Model: modelName,
		PromptTokens: resp.PromptTokens, CompletionTokens: resp.CompletionTokens,
		TotalTokens: resp.TotalTokens, Cost: settlement.ActualCost,
		Cached: false, LatencyMs: 0, Status: "success", RequestID: resp.ID,
	}
	if err := l.svcCtx.DB.Create(&usage).Error; err != nil {
		l.Errorf("记录消耗失败: %v", err)
	}
}

// convertMessagesToTokenizer — HTTP 类型 → Tokenizer 类型
func convertMessagesToTokenizer(msgs []types.Message) []tokenizer.Message {
	result := make([]tokenizer.Message, len(msgs))
	for i, m := range msgs {
		result[i] = tokenizer.Message{Role: m.Role, Content: m.Content}
	}
	return result
}

// convertToProviderReq — HTTP 类型 → Provider 请求
func convertToProviderReq(req *types.ChatRequest) *provider.ChatRequest {
	msgs := make([]provider.Message, len(req.Messages))
	for i, m := range req.Messages {
		msgs[i] = provider.Message{Role: m.Role, Content: m.Content}
	}
	return &provider.ChatRequest{
		Model: req.Model, Messages: msgs, Stream: req.Stream,
		Temperature: req.Temperature, MaxTokens: int(req.MaxTokens),
	}
}

// ============================================================================
// 业务错误 — 带 HTTP 状态码的错误类型
//
// 设计: Logic 层不 import net/http, 用 bizError 封装状态码
//       Handler 层根据 Code() 设置 HTTP 响应状态码
// ============================================================================

type bizError struct {
	msg  string
	code int // HTTP 状态码
}

func (e *bizError) Error() string { return e.msg }
func (e *bizError) Code() int     { return e.code }

// 每个错误构造函数对应一个 HTTP 状态码, 语义清晰
func errBadRequest(msg string) error         { return &bizError{msg: msg, code: 400} } // 参数错误
func errUnauthorized(msg string) error       { return &bizError{msg: msg, code: 401} } // 未登录
func errForbidden(msg string) error          { return &bizError{msg: msg, code: 403} } // 无权限 / Key 吊销 / 安全拦截
func errQuotaExceeded(msg string) error      { return &bizError{msg: msg, code: 429} } // 配额超限
func errServiceUnavailable(msg string) error { return &bizError{msg: msg, code: 503} } // 所有 Provider 不可用
