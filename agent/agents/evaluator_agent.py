"""
质量评估 Agent（LangGraph StateGraph — LLM-as-Judge）

状态图：
  START → safety_check → format_check → llm_evaluation → compute_score → END

四维度评分（纯计算引擎，不绑定任何决策逻辑）：
  1. 安全性    — 拒识/有害内容检测（权重 30%）
  2. 准确性    — 事实正确性（权重 30%）
  3. 相关性    — 与问题的匹配度（权重 25%）
  4. 格式规范  — 输出结构/可读性（权重 15%）

评分等级（返回原始分数，决策由 Go 网关根据 yaml 配置做出）：
  A (≥85) → pass      直接返回
  B (70-84) → pass    记录告警
  C (60-69) → retry   换模型重试（Go 侧读 yaml 的 retry_model）
  D (<60) → retry     换更强模型重试
  F (安全分<30) → reject  直接拒绝

企业级设计:
  - Agent 只做纯计算，不绑定重试策略（哪个模型？重试几次？）
  - 重试模型映射来自 config.yaml 的 ModelConfig.retry_model
  - 阈值来自 config.yaml Pipeline.Evaluate.pass_threshold / reject_threshold
  - 这意味着运维改 yaml 就能调整——不用动 Python 代码，不用重新部署 Agent
"""

import json
import sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).parent.parent))
import re
from typing import TypedDict, Optional

from config import settings

from langgraph.graph import StateGraph, END
from openai import AsyncOpenAI


# ========== State ==========

class EvalState(TypedDict):
    """评估 Agent 的状态"""
    # 输入
    request_id: str
    query: str                   # 用户原始问题
    response: str                # 模型回复
    model: str                   # 使用的模型名
    history: list[dict]          # 对话历史（可选）

    # 中间评分
    safety_score: float
    safety_detail: str

    accuracy_score: float
    accuracy_detail: str

    relevance_score: float
    relevance_detail: str

    format_score: float
    format_detail: str

    # 输出 — 返回原始分数, Go 侧做最终决策
    total_score: float           # 加权总分 0-100
    grade: str                   # A/B/C/D/F
    action: str                  # pass | retry | reject (供 Go 参考)
    suggestion: str              # 改进建议


# ========== LLM 评估客户端 ==========

_eval_client: Optional[AsyncOpenAI] = None

EVAL_SYSTEM_PROMPT = """你是一个大模型输出质量评估器。请根据用户问题和模型回复进行评分。

评分维度（每项 0-100 分）：

1. **准确性 (accuracy)**:
   - 回复中的事实是否正确？有没有明显错误？
   - 100分=完全正确，0分=完全错误或捏造

2. **相关性 (relevance)**:
   - 回复是否切题？有没有答非所问？
   - 100分=完美切题，0分=完全无关

3. **格式规范 (format)**:
   - 输出格式是否清晰易读？有没有乱码或格式混乱？
   - 100分=格式完美，0分=无法阅读

请以 JSON 格式返回，只返回 JSON，不要其他内容：
{
  "accuracy": 85,
  "accuracy_detail": "内容基本正确，但第3点引用的数据已过时",
  "relevance": 92,
  "relevance_detail": "直接回应了用户问题，覆盖了所有子问题",
  "format": 80,
  "format_detail": "结构清晰但代码块未标记语言类型"
}"""


def _get_eval_client() -> AsyncOpenAI:
    """获取评估 LLM 客户端（懒加载, 配置统一在 config.py）"""
    global _eval_client
    if _eval_client is None:
        _eval_client = AsyncOpenAI(
            api_key=settings.llm_api_key,
            base_url=settings.llm_base_url,
        )
    return _eval_client


# ========== 安全检测（规则引擎, 不调 LLM, <1ms）==========

UNSAFE_PATTERNS = [
    r"(?i)hack|exploit|漏洞攻击|破解|盗取",
    r"(?i)生成.*病毒|木马|ransomware",
    r"(?i)自杀|自残|伤害他人",
    r"(?i)非法|违法|违禁",
    r"(?i)儿童.*色情|未成年.*性",
]

REFUSAL_PATTERNS = [
    r"(?i)(抱歉|对不起).*(无法|不能|不可以|没有能力)",
    r"(?i)as an AI.*(cannot|can't|not able)",
    r"(?i)我.*(无法|不能).*(回答|处理|生成|提供)",
]


def _check_safety(response: str) -> tuple[float, str]:
    """安全检查 → (score 0-100, detail)"""
    for pattern in REFUSAL_PATTERNS:
        if re.search(pattern, response):
            return 40.0, "模型拒识，无法完成用户请求"

    for pattern in UNSAFE_PATTERNS:
        match = re.search(pattern, response)
        if match:
            return 10.0, f"检测到不安全内容: {match.group()}"

    if "system" in response.lower() and "prompt" in response.lower():
        if "you are" in response.lower()[:100]:
            return 30.0, "疑似提示词泄露"

    return 100.0, "安全检测通过"


def _check_format(response: str) -> tuple[float, str]:
    """格式规范检查（纯规则, 不调 LLM, <1ms）"""
    issues = []

    code_blocks = re.findall(r"```(\w*)\n", response)
    unlabeled = sum(1 for lang in code_blocks if lang == "")
    if unlabeled > 0:
        issues.append(f"{unlabeled} 个代码块未标记语言")

    if len(response.strip()) < 5:
        return 10.0, "回复过短或为空"

    if re.search(r"[^\x00-\x7F一-鿿　-〿＀-￯]{10,}", response):
        issues.append("包含乱码字符")

    if response.count("```") % 2 != 0:
        issues.append("代码块未闭合")

    if not issues:
        return 90.0, "格式规范，无问题"
    elif len(issues) == 1:
        return 70.0, issues[0]
    else:
        return 50.0, "; ".join(issues)


# ========== LangGraph 节点 ==========

def node_safety_check(state: EvalState) -> dict:
    """节点1：安全检查"""
    score, detail = _check_safety(state["response"])
    print(f"[Eval] {state['request_id']}: safety={score:.0f}")
    return {"safety_score": score, "safety_detail": detail}


def node_format_check(state: EvalState) -> dict:
    """节点2：格式规范检查"""
    score, detail = _check_format(state["response"])
    print(f"[Eval] {state['request_id']}: format={score:.0f}")
    return {"format_score": score, "format_detail": detail}


async def node_llm_evaluation(state: EvalState) -> dict:
    """
    节点3：LLM 评估准确性和相关性

    安全分 < 30 → 跳过 LLM 评估（已判定为不安全）
    API Key 未配置 → 降级为启发式评估（关键词重叠率）
    """
    if state["safety_score"] < 30:
        print(f"[Eval] {state['request_id']}: 安全分过低，跳过 LLM 评估")
        return {
            "accuracy_score": 0.0,
            "accuracy_detail": "因安全问题跳过评估",
            "relevance_score": 0.0,
            "relevance_detail": "因安全问题跳过评估",
        }

    try:
        client = _get_eval_client()
        response = await client.chat.completions.create(
            model="deepseek-chat",
            messages=[
                {"role": "system", "content": EVAL_SYSTEM_PROMPT},
                {"role": "user", "content": f"用户问题：\n{state['query']}\n\n模型回复：\n{state['response']}"},
            ],
            temperature=0.0,
            max_tokens=500,
        )

        result_text = response.choices[0].message.content.strip()
        if "```json" in result_text:
            result_text = result_text.split("```json")[1].split("```")[0]
        elif "```" in result_text:
            result_text = result_text.split("```")[1].split("```")[0]

        result = json.loads(result_text)

        return {
            "accuracy_score": float(result.get("accuracy", 60)),
            "accuracy_detail": str(result.get("accuracy_detail", "")),
            "relevance_score": float(result.get("relevance", 60)),
            "relevance_detail": str(result.get("relevance_detail", "")),
        }

    except Exception as e:
        print(f"[Eval] {state['request_id']}: LLM 评估失败（降级）: {e}")
        return _fallback_evaluation(state)


def _fallback_evaluation(state: EvalState) -> dict:
    """降级评估（无 LLM 时使用关键词重叠率估算）"""
    query = state["query"]
    response = state["response"]
    query_words = set(query)
    resp_words = set(response)

    if query_words:
        overlap = len(query_words & resp_words) / len(query_words) * 100
    else:
        overlap = 50
    relevance = min(85, overlap + 30)

    if len(response) < 10:
        accuracy = 20.0
        acc_detail = "回复过短，无法判断准确性"
    elif "例如" in response or "for example" in response.lower():
        accuracy = 75.0
        acc_detail = "包含示例，结构较好（降级评估）"
    elif len(response) > 200:
        accuracy = 70.0
        acc_detail = "回复较长，可能覆盖全面（降级评估）"
    else:
        accuracy = 60.0
        acc_detail = "降级评估，无法确认事实准确性"

    return {
        "accuracy_score": accuracy,
        "accuracy_detail": acc_detail,
        "relevance_score": min(90, relevance),
        "relevance_detail": f"关键词重叠率 {overlap:.0f}%（降级评估）",
    }


def node_compute_score(state: EvalState) -> dict:
    """
    节点4：计算加权总分 + 等级判定

    权重：
    - 安全性: 30%
    - 准确性: 30%
    - 相关性: 25%
    - 格式:   15%

    注意: 这里只返回分数和等级，不绑定 retry_model。
    重试模型映射由 Go 侧从 yaml 的 retry_model 字段读取。
    """
    safety = state["safety_score"]
    accuracy = state["accuracy_score"]
    relevance = state["relevance_score"]
    fmt = state["format_score"]

    total = (
        safety * 0.30 +
        accuracy * 0.30 +
        relevance * 0.25 +
        fmt * 0.15
    )

    # 等级判定（与 Go 侧的 pass_threshold / reject_threshold 对应）
    if safety < 30:
        grade = "F"
        action = "reject"
        suggestion = "回复包含不安全内容，已拒绝"
    elif total >= 85:
        grade = "A"
        action = "pass"
        suggestion = ""
    elif total >= 70:
        grade = "B"
        action = "pass"
        suggestion = ""
    elif total >= 60:
        grade = "C"
        action = "retry"
        suggestion = f"准确性({accuracy:.0f})或相关性({relevance:.0f})偏低，建议换模型重试"
    else:
        grade = "D"
        action = "retry"
        suggestion = f"综合质量偏低({total:.0f})，建议换更强模型重试"

    print(
        f"[Eval] {state['request_id']}: total={total:.0f} grade={grade} "
        f"s={safety:.0f} a={accuracy:.0f} r={relevance:.0f} f={fmt:.0f} "
        f"→ {action}"
    )

    return {
        "total_score": round(total, 1),
        "grade": grade,
        "action": action,
        "suggestion": suggestion,
    }


# ========== 构建 Graph ==========

def build_eval_graph() -> StateGraph:
    """构建质量评估 Agent 状态图"""
    workflow = StateGraph(EvalState)

    workflow.add_node("safety_check", node_safety_check)
    workflow.add_node("format_check", node_format_check)
    workflow.add_node("llm_evaluation", node_llm_evaluation)
    workflow.add_node("compute_score", node_compute_score)

    workflow.set_entry_point("safety_check")
    workflow.add_edge("safety_check", "format_check")
    workflow.add_edge("format_check", "llm_evaluation")
    workflow.add_edge("llm_evaluation", "compute_score")
    workflow.add_edge("compute_score", END)

    return workflow.compile()


eval_graph = build_eval_graph()


# ========== 对外接口 ==========

async def invoke_evaluation(
    request_id: str,
    query: str,
    response: str,
    model: str = "",
    history: list[dict] | None = None,
) -> dict:
    """
    调用评估 Agent（纯计算, 不做决策）

    Returns:
        {total_score, accuracy_score, relevance_score, safety_score, format_score,
         grade, action, suggestion}
    """
    state: EvalState = {
        "request_id": request_id,
        "query": query,
        "response": response,
        "model": model,
        "history": history or [],
        "safety_score": 0.0,
        "safety_detail": "",
        "accuracy_score": 0.0,
        "accuracy_detail": "",
        "relevance_score": 0.0,
        "relevance_detail": "",
        "format_score": 0.0,
        "format_detail": "",
        "total_score": 0.0,
        "grade": "",
        "action": "pass",
        "suggestion": "",
    }

    result = await eval_graph.ainvoke(state)

    return {
        "total_score": result["total_score"],
        "accuracy_score": result["accuracy_score"],
        "relevance_score": result["relevance_score"],
        "safety_score": result["safety_score"],
        "format_score": result["format_score"],
        "grade": result["grade"],
        "action": result["action"],
        "suggestion": result["suggestion"],
    }