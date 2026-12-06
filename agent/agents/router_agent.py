"""
智能路由 Agent（LangGraph StateGraph 实现）

状态图：
  START → analyze_complexity → make_decision → END

决策因子：
  1. 问题复杂度（知识覆盖 / 推理深度 / 上下文长度 / 任务类型 四维评分）
  2. 用户预算余额
  3. 模型特性（成本 / 延迟 / 能力）
  4. 降级策略（首选不可用时自动选择备选）
"""

from dataclasses import dataclass, field
from typing import Annotated, Sequence, TypedDict

from langgraph.graph import StateGraph, END


# ========== State 定义 ==========

class RouterState(TypedDict):
    """路由 Agent 的状态"""
    # 输入
    request_id: str
    messages: list[dict]           # [{role, content}, ...]
    budget: float                  # 用户剩余预算 USD
    preferred_provider: str        # 用户偏好 Provider（可为空）

    # 中间结果
    complexity: str                # simple | medium | complex
    complexity_scores: dict        # {knowledge, reasoning, context_len, task_type} 各 1-10

    # 输出
    recommended_model: str
    recommended_provider: str
    confidence: float
    reason: str
    estimated_cost: float
    alternatives: list[dict]       # [{model, provider, cost, priority}, ...]


# ========== 模型信息表 ==========

MODEL_REGISTRY = [
    # (model, provider, cost_per_1k_tokens, speed, capability_score)
    # capability: 1-10, cost: USD
    {"model": "deepseek-chat",      "provider": "deepseek", "cost_1k": 0.00021, "speed": 9, "capability": 6},
    {"model": "deepseek-reasoner",  "provider": "deepseek", "cost_1k": 0.00137, "speed": 5, "capability": 8},
    {"model": "gpt-4o-mini",        "provider": "openai",   "cost_1k": 0.00037, "speed": 8, "capability": 5},
    {"model": "gpt-4o",             "provider": "openai",   "cost_1k": 0.00625, "speed": 6, "capability": 9},
    {"model": "glm-4-flash",        "provider": "zhipu",    "cost_1k": 0.00007, "speed": 9, "capability": 5},
    {"model": "glm-4-plus",         "provider": "zhipu",    "cost_1k": 0.00700, "speed": 5, "capability": 9},
]

# 按 capability 排序的模型列表（降级时使用）
MODELS_BY_CAPABILITY = sorted(MODEL_REGISTRY, key=lambda m: m["capability"], reverse=True)


# ========== 复杂度分析 ==========

def analyze_complexity_rule_based(messages: list[dict]) -> tuple[str, dict]:
    """
    基于规则的问题复杂度分析

    四维度评分：
    - knowledge: 需要的知识广度（1-10）
    - reasoning: 需要的推理深度（1-10）
    - context_len: 上下文长度（1-10）
    - task_type: 任务类型复杂度（1-10）

    TODO: 生产环境可替换为调用 LLM 做语义分析
    """
    # 提取用户最后一条消息
    user_content = ""
    for msg in reversed(messages):
        if msg.get("role") == "user":
            user_content = msg.get("content", "")
            break

    content_lower = user_content.lower()
    content_len = len(user_content)

    # ---- 知识覆盖评分 ----
    knowledge_keywords = [
        "原理", "为什么", "解释", "定义", "概念", "历史", "背景",
        "how", "why", "explain", "define", "what is",
        "量子", "相对论", "区块链", "神经网络", "深度学习",
    ]
    knowledge_hits = sum(1 for kw in knowledge_keywords if kw in content_lower)
    knowledge = min(10, 3 + knowledge_hits * 2)

    # ---- 推理深度评分 ----
    reasoning_keywords = [
        "分析", "推理", "比较", "对比", "判断", "评估", "预测",
        "analyze", "compare", "evaluate", "predict", "reason",
        "逻辑", "推导", "证明", "矛盾", "悖论",
        "代码", "debug", "优化", "算法", "复杂度",
        "数学", "原理", "为什么", "优缺点",
    ]
    reasoning_hits = sum(1 for kw in reasoning_keywords if kw in content_lower)
    reasoning = min(10, 3 + reasoning_hits * 2)

    # ---- 上下文长度评分 ----
    total_chars = sum(len(m.get("content", "")) for m in messages)
    if total_chars < 200:
        context_len = 2
    elif total_chars < 1000:
        context_len = 4
    elif total_chars < 3000:
        context_len = 7
    else:
        context_len = 10

    # ---- 任务类型评分 ----
    task_keywords_complex = [
        "写代码", "实现", "设计", "架构", "重构",
        "翻译", "数学", "证明", "对比", "比较",
        "code", "implement", "design", "architecture",
        "总结这篇", "概括", "summarize",
    ]
    task_keywords_simple = [
        "你好", "谢谢", "再见", "什么是", "告诉我",
        "hello", "hi", "thanks", "what's",
    ]
    complex_hits = sum(1 for kw in task_keywords_complex if kw in content_lower)
    simple_hits = sum(1 for kw in task_keywords_simple if kw in content_lower)

    if complex_hits >= 2:
        task_type = 9
    elif complex_hits >= 1:
        task_type = 7
    elif simple_hits >= 1:
        task_type = 2
    else:
        task_type = 5

    # ---- 综合复杂度 ----
    avg_score = (knowledge + reasoning + context_len + task_type) / 4

    # 推理深度≥8 或 知识+推理≥15 → 直接判定 complex
    if reasoning >= 8 or (knowledge + reasoning) >= 15:
        complexity = "complex"
    elif avg_score >= 6.5:
        complexity = "complex"
    elif avg_score >= 4:
        complexity = "medium"
    else:
        complexity = "simple"

    return complexity, {
        "knowledge": knowledge,
        "reasoning": reasoning,
        "context_len": context_len,
        "task_type": task_type,
    }


# ========== 模型决策 ==========

def _select_models(
    complexity: str,
    budget: float,
    preferred_provider: str = "",
) -> dict:
    """
    根据复杂度和预算选择最优模型

    策略：
    - simple:  便宜 + 快（deepseek-chat, glm-4-flash）
    - medium:  平衡（deepseek-reasoner, gpt-4o-mini）
    - complex: 最强（gpt-4o, glm-4-plus）
    - 预算不足时自动降级
    """
    # 根据复杂度筛选候选
    if complexity == "complex":
        preferred_capability = 9
        preferred_speed = 5
    elif complexity == "medium":
        preferred_capability = 7
        preferred_speed = 7
    else:  # simple
        preferred_capability = 4
        preferred_speed = 9

    # 打分：capability 匹配 + speed 匹配 + cost 惩罚 + provider 偏好加分
    def score_model(m: dict) -> float:
        s = 0.0
        # capability 权重最高
        s += 4.0 * (1.0 - abs(m["capability"] - preferred_capability) / 10.0)
        # speed 次之
        s += 2.0 * (1.0 - abs(m["speed"] - preferred_speed) / 10.0)
        # cost 用平滑公式：越便宜分越高（避免硬截断）
        cost_norm = 1.0 / (1.0 + m["cost_1k"] * 500)
        s += 2.0 * cost_norm
        # Provider 偏好加分
        if preferred_provider and m["provider"] == preferred_provider:
            s += 1.0
        # 预算不足惩罚
        if m["cost_1k"] > budget * 0.3:
            s -= 2.0
        return s

    scored = []
    for m in MODEL_REGISTRY:
        s = score_model(m)
        scored.append({**m, "score": round(s, 2)})

    scored.sort(key=lambda x: x["score"], reverse=True)

    # 最佳模型
    best = scored[0]

    # 备选（不同 provider 的 top-2）
    seen_providers = {best["provider"]}
    alternatives = []
    for m in scored[1:]:
        if m["provider"] not in seen_providers and len(alternatives) < 2:
            alternatives.append(m)
            seen_providers.add(m["provider"])

    return {
        "recommended_model": best["model"],
        "recommended_provider": best["provider"],
        "confidence": round(min(0.95, best["score"] / 10.0), 2),
        "estimated_cost": round(best["cost_1k"] * 2, 6),  # 估算 2K tokens
        "alternatives": [
            {
                "model": alt["model"],
                "provider": alt["provider"],
                "cost": round(alt["cost_1k"] * 2, 6),
                "priority": i + 2,
            }
            for i, alt in enumerate(alternatives)
        ],
    }


# ========== LangGraph 节点 ==========

def node_analyze_complexity(state: RouterState) -> dict:
    """节点1：分析问题复杂度"""
    complexity, scores = analyze_complexity_rule_based(state["messages"])
    return {
        "complexity": complexity,
        "complexity_scores": scores,
    }


def node_make_decision(state: RouterState) -> dict:
    """节点2：做出模型选择"""
    result = _select_models(
        complexity=state["complexity"],
        budget=state["budget"],
        preferred_provider=state.get("preferred_provider", ""),
    )

    # 生成可解释理由
    complexity_labels = {
        "simple": "简单问题（知识/推理需求低）",
        "medium": "中等复杂问题（需要一定推理能力）",
        "complex": "复杂问题（需要强推理和广知识覆盖）",
    }
    reason = (
        f"{complexity_labels.get(state['complexity'], '未知复杂度')}，"
        f"预算 ${state['budget']:.4f}，"
        f"综合成本/能力/速度评分，选择 {result['recommended_model']}"
    )

    return {
        "recommended_model": result["recommended_model"],
        "recommended_provider": result["recommended_provider"],
        "confidence": result["confidence"],
        "reason": reason,
        "estimated_cost": result["estimated_cost"],
        "alternatives": result["alternatives"],
    }


# ========== 构建 Graph ==========

def build_router_graph() -> StateGraph:
    """构建智能路由 Agent 的状态图"""
    workflow = StateGraph(RouterState)

    # 添加节点
    workflow.add_node("analyze_complexity", node_analyze_complexity)
    workflow.add_node("make_decision", node_make_decision)

    # 添加边
    workflow.set_entry_point("analyze_complexity")
    workflow.add_edge("analyze_complexity", "make_decision")
    workflow.add_edge("make_decision", END)

    return workflow.compile()


# ========== 全局 Agent 实例 ==========

router_graph = build_router_graph()


# ========== 对外接口 ==========

async def invoke_router(
    request_id: str,
    messages: list[dict],
    budget: float = 1.0,
    preferred_provider: str = "",
) -> dict:
    """
    调用路由 Agent，返回推荐结果

    Args:
        request_id: 请求 ID
        messages: 对话历史 [{role, content}, ...]
        budget: 用户剩余预算
        preferred_provider: 用户偏好的 Provider

    Returns:
        {recommended_model, recommended_provider, confidence, reason,
         complexity, estimated_cost, alternatives}
    """
    state: RouterState = {
        "request_id": request_id,
        "messages": messages,
        "budget": budget,
        "preferred_provider": preferred_provider,
        "complexity": "",
        "complexity_scores": {},
        "recommended_model": "",
        "recommended_provider": "",
        "confidence": 0.0,
        "reason": "",
        "estimated_cost": 0.0,
        "alternatives": [],
    }

    result = await router_graph.ainvoke(state)

    return {
        "complexity": result["complexity"],
        "complexity_scores": result["complexity_scores"],
        "recommended_model": result["recommended_model"],
        "recommended_provider": result["recommended_provider"],
        "confidence": result["confidence"],
        "reason": result["reason"],
        "estimated_cost": result["estimated_cost"],
        "alternatives": result["alternatives"],
    }