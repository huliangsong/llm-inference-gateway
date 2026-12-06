"""
语义缓存 Agent（LangGraph StateGraph 实现）

状态图：
  START → extract_query → search_cache → verify_or_return → END

核心逻辑：
  1. 提取用户问题 → Embedding 向量化
  2. 在 Milvus 向量库检索 Top-3 相似历史 Q&A
  3. 两阶段验证：
     - 余弦相似度 ≥ 0.92 → 直接返回缓存
     - 0.85 ≤ 相似度 < 0.92 → 轻量模型二次语义确认
     - 相似度 < 0.85 → 不走缓存

当前状态：
  ✅ LangGraph 状态图完整
  ✅ 两阶段验证已实现
  ⚠️ Milvus/Embedding 模块 5 接入后真实向量检索生效
"""

import sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).parent.parent))

from typing import TypedDict, Optional

from config import settings
from embedding.embedder import embedder
from embedding.milvus_client import milvus
from langgraph.graph import StateGraph, END
from openai import AsyncOpenAI

# ========== State ==========

class CacheState(TypedDict):
    """缓存 Agent 的状态"""
    # 输入
    request_id: str
    query: str                   # 用户问题原文
    messages: list[dict]         # 完整对话历史

    # 中间结果
    query_embedding: Optional[list[float]]  # 查询向量
    top_results: list[dict]      # Milvus 检索结果

    # 输出
    hit: bool                    # 是否命中缓存
    cached_response: str         # 缓存的回复
    similarity: float            # 最高相似度
    decision: str                # direct_cache | verify | no_cache
    verify_needed: str           # "true" | "false"


# ========== 全局实例（从 embedding 模块导入） ==========

# milvus 和 embedder 已从 embedding 模块导入，见顶部 import
# 二次确认用轻量 LLM（API Key 来自 config.py → 环境变量）
_verify_client: Optional[AsyncOpenAI] = None


def _get_verify_client() -> AsyncOpenAI:
    """获取二次确认 LLM 客户端（懒加载, 配置统一在 config.py）"""
    global _verify_client
    if _verify_client is None:
        _verify_client = AsyncOpenAI(
            api_key=settings.llm_api_key,
            base_url=settings.llm_base_url,
        )
    return _verify_client


# ========== 相似度阈值 ==========

DIRECT_CACHE_THRESHOLD = 0.92   # 直接缓存
VERIFY_THRESHOLD = 0.85        # 需要二次确认
# 低于 0.85 → 不走缓存


# ========== 二次确认：LLM 语义一致性判断 ==========

VERIFY_PROMPT = """你是一个语义相似度判断器。请判断以下两个问题是否在语义上是相同的。

历史问题：{original}
当前问题：{current}

判断标准：
- 核心意图相同 → YES（即使措辞不同）
- 答案可以复用 → YES
- 核心意图不同 → NO
- 一个有子问题/附加条件而另一个没有 → NO

请只回答 YES 或 NO。"""


async def _verify_semantic_match(
    original_question: str,
    new_question: str,
    model: str = "deepseek-chat",
) -> bool:
    """
    用轻量 LLM 确认两个问题是否语义一致

    Args:
        original_question: 历史缓存的问题
        new_question: 当前用户问题
        model: 确认用模型（轻量、低成本）

    Returns:
        True: 语义一致，可复用缓存
        False: 语义不同，不走缓存
    """
    if not original_question or not new_question:
        return False

    # 快速排除：完全相同
    if original_question.strip() == new_question.strip():
        return True
# 这一块记得改写成langchain调用
    try:
        client = _get_verify_client()
        prompt = VERIFY_PROMPT.format(
            original=original_question,
            current=new_question,
        )

        response = await client.chat.completions.create(
            model=model,
            messages=[{"role": "user", "content": prompt}],
            temperature=0.0,  # 零温度确保一致性
            max_tokens=10,
        )

        answer = response.choices[0].message.content.strip().upper()
        print(f"[Cache Verify] '{original_question[:30]}...' vs '{new_question[:30]}...' → {answer}")
        return answer == "YES"

    except Exception as e:
        # API Key 未配置或网络异常 → 保守策略：不缓存
        print(f"[Cache Verify] LLM 调用失败（降级为不缓存）: {e}")
        return False


# ========== LangGraph 节点 ==========

async def node_extract_query(state: CacheState) -> dict:
    """提取用户问题 → Embedding 向量化 (async, API 调用不阻塞)"""
    query = state.get("query", "")
    if not query:
        for msg in reversed(state.get("messages", [])):
            if msg.get("role") == "user":
                query = msg.get("content", "")
                break

    # 异步向量化: API 优先 → BGE 兜底 → 空向量 = 缓存跳过
    embedding = await embedder.encode(query)

    print(f"[Cache] {state['request_id']}: query_len={len(query)} dim={len(embedding)} mode={embedder.mode}")
    return {
        "query": query,
        "query_embedding": embedding,
    }


def node_search_cache(state: CacheState) -> dict:
    """在 Milvus 中检索相似缓存"""
    embedding = state["query_embedding"]

    if not embedding or all(v == 0.0 for v in embedding):
        # Embedding 模型未就绪，跳过
        return {"top_results": []}

    results = milvus.search(embedding, top_k=3)
    best_sim = results[0]["similarity"] if results else 0.0

    if results:
        print(f"[Cache] {state['request_id']}: top_result sim={best_sim:.3f}")

    return {
        "top_results": results,
    }


async def node_verify_or_return(state: CacheState) -> dict:
    """
    两阶段缓存验证

    阶段1：相似度 ≥ DIRECT_CACHE_THRESHOLD → 直接返回缓存
    阶段2：VERIFY_THRESHOLD ≤ 相似度 < DIRECT_CACHE_THRESHOLD → 二次确认
    不命中：相似度 < VERIFY_THRESHOLD → 不走缓存
    """
    results = state["top_results"]

    if not results:
        return {
            "hit": False,
            "cached_response": "",
            "similarity": 0.0,
            "decision": "no_cache",
            "verify_needed": "false",#不需要二次验证
        }

    best = results[0]
    similarity = best.get("similarity", 0.0)

    if similarity >= DIRECT_CACHE_THRESHOLD:
        # 阶段1：直接命中
        print(f"[Cache] {state['request_id']}: ✅ 直接命中 sim={similarity:.3f}")
        # 热点续期：刷新 TTL，避免高频问题被清理
        _touch_cache(best.get("id", 0))
        return {
            "hit": True,
            "cached_response": best.get("response", ""),
            "similarity": similarity,
            "decision": "direct_cache",
            "verify_needed": "false",
        }

    elif similarity >= VERIFY_THRESHOLD:
        # 阶段2：轻量模型二次语义确认
        print(f"[Cache] {state['request_id']}: ⚠️ 进入二次确认 sim={similarity:.3f}")

        cached_question = best.get("question", "")
        current_question = state.get("query", "")
        is_same = await _verify_semantic_match(
            original_question=cached_question,
            new_question=current_question,
        )

        if is_same:
            print(f"[Cache] {state['request_id']}: ✅ 二次确认通过，返回缓存")
            _touch_cache(best.get("id", 0))
            return {
                "hit": True,
                "cached_response": best.get("response", ""),
                "similarity": similarity,
                "decision": "verify_confirmed",
                "verify_needed": "false",
            }
        else:
            print(f"[Cache] {state['request_id']}: ❌ 二次确认不通过，不走缓存")
            return {
                "hit": False,
                "cached_response": "",
                "similarity": similarity,
                "decision": "verify_rejected",
                "verify_needed": "false",
            }

    else:
        # 不命中
        print(f"[Cache] {state['request_id']}: ❌ 不命中 sim={similarity:.3f}")
        return {
            "hit": False,
            "cached_response": "",
            "similarity": similarity,
            "decision": "no_cache",
            "verify_needed": "false",
        }


# ========== 热点续期 ==========

def _touch_cache(cache_id: int):
    """异步续期：缓存命中时刷新 created_at，防止热点数据被 TTL 清理"""
    if cache_id and cache_id > 0:
        try:
            milvus.touch(cache_id)
        except Exception:
            pass


# ========== 构建 Graph ==========

def build_cache_graph() -> StateGraph:
    """构建语义缓存 Agent 状态图"""
    workflow = StateGraph(CacheState)
# "extract_query"这个节点，把用户的问题向量化放到状态字典里面
    workflow.add_node("extract_query", node_extract_query)
    workflow.add_node("search_cache", node_search_cache)
    workflow.add_node("verify_or_return", node_verify_or_return)

    workflow.set_entry_point("extract_query")
#     # # 等价于：
# from langgraph.graph import START
# workflow.add_edge(START, "extract_query")
    workflow.add_edge("extract_query", "search_cache")
    workflow.add_edge("search_cache", "verify_or_return")
    workflow.add_edge("verify_or_return", END)

    return workflow.compile()


# ========== 全局 Agent 实例 ==========

cache_graph = build_cache_graph()


# ========== 对外接口 ==========

async def invoke_cache(
    request_id: str,
    messages: list[dict],
    query: str = "",
) -> dict:
    """
    调用缓存 Agent

    Returns:
        {hit, cached_response, similarity, decision, verify_needed}
    """
    state: CacheState = {
        "request_id": request_id,
        "query": query,
        "messages": messages,
        "query_embedding": None,
        "top_results": [],
        "hit": False,
        "cached_response": "",
        "similarity": 0.0,
        "decision": "no_cache",
        "verify_needed": "false",
    }

    result = await cache_graph.ainvoke(state)

    return {
        "hit": result["hit"],
        "cached_response": result["cached_response"],
        "similarity": result["similarity"],
        "decision": result["decision"],
        "verify_needed": result["verify_needed"],
    }


async def store_cache(
    query: str,
    response: str,
    model: str = "",
) -> bool:
    """存入缓存 (async embedding)"""
    embedding = await embedder.encode(query)
    if not embedding:
        return False  # Embedding 不可用, 跳过存入
    return milvus.insert(
        question=query,
        response=response,
        embedding=embedding,
        model=model,
    )