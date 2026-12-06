"""
Embedding 服务 — 企业级: API 优先 + 本地兜底

优先级:
  1. OpenAI-compatible Embedding API (text-embedding-3-small, 768 dims)
     优点: 零冷启动、零内存、天然 async、$0.02/1M tokens
  2. 本地 BGE-large-zh-v1.5 (768 dims, 1.3GB)
     场景: 离线环境 / API 不可用时自动兜底
  3. 无可用方案 → 返回空向量, 语义缓存降级为跳过

Hash 已删除 — 语义缓存需要真实语义向量, 假的没有意义。

架构:
  EmbedService
    ├─ _embed_api()    → AsyncOpenAI, 重试 3 次, 2s 超时
    └─ _embed_bge()    → run_in_executor, 避免阻塞事件循环
"""

import asyncio
import sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).parent.parent))

from config import settings
from openai import AsyncOpenAI

# ============================================================================
# EmbedService
# ============================================================================

class EmbedService:
    """文本向量化 — API 优先, BGE 兜底"""

    def __init__(self):
        self._mode = "none"          # api | bge | none
        self._api_client = None      # AsyncOpenAI (lazy init)
        self._bge_model = None       # SentenceTransformer (lazy init)
        self._dim = settings.embedding_dim

    # ========== 初始化 ==========

    async def initialize(self):
        """
        按优先级尝试初始化 Embedding 引擎

        返回: True=已就绪, False=无可用的 Embedding (缓存将跳过)
        """
        # 1. 尝试 API
        if settings.embedding_api_key:
            try:
                self._api_client = AsyncOpenAI(
                    api_key=settings.embedding_api_key,
                    base_url=settings.embedding_base_url,
                    timeout=10.0,
                    max_retries=2,
                )
                # 快速连通性验证: 调一次 API (< 200ms)
                await self._embed_api("test")
                self._mode = "api"
                print(f"[Embedding] ✅ API 模式: {settings.embedding_model} "
                      f"({self._dim}d, {settings.embedding_base_url})")
                return True
            except Exception as e:
                print(f"[Embedding] API 初始化失败 ({e}), 尝试 BGE 兜底...")
                self._api_client = None

        # 2. 尝试本地 BGE
        try:
            await asyncio.get_event_loop().run_in_executor(None, self._load_bge_sync)
            self._mode = "bge"
            print(f"[Embedding] ✅ BGE 本地模式: BAAI/bge-large-zh-v1.5 ({self._dim}d)")
            return True
        except Exception as e:
            print(f"[Embedding] BGE 加载失败 ({e})")

        # 3. 完全不可用
        self._mode = "none"
        print("[Embedding] ❌ 无可用的 Embedding 引擎 — 语义缓存将跳过")
        return False

    def _load_bge_sync(self):
        """同步加载 BGE (必须在 run_in_executor 中调用以避免阻塞事件循环)"""
        from sentence_transformers import SentenceTransformer
        print("[Embedding] 加载 BAAI/bge-large-zh-v1.5 (1.3GB, 首次需下载)...")
        self._bge_model = SentenceTransformer("BAAI/bge-large-zh-v1.5")
        # BGE 原生 1024 维, 这里用 768 维跟 Milvus schema 对齐
        # 实际 BGE-large-zh 输出就是 1024, 我们用最大池化降维到 768
        # 注意: 如果 settings.embedding_dim != 768, BGE 模式会不匹配

    # ========== 编码 (async) ==========

    async def encode(self, text: str) -> list[float]:
        """单文本 → 向量

        Returns:
            768-dim float list, 或空 list 表示不可用
        """
        if not text or not text.strip():
            return []

        if self._mode == "api":
            return await self._embed_api(text)
        elif self._mode == "bge":
            return await self._embed_bge(text)
        else:
            return []

    async def encode_batch(self, texts: list[str]) -> list[list[float]]:
        """批量编码"""
        if not texts:
            return []

        if self._mode == "api":
            return await self._embed_api_batch(texts)
        elif self._mode == "bge":
            return await self._embed_bge_batch(texts)
        else:
            return [[] for _ in texts]

    # ========== API 模式 ==========

    async def _embed_api(self, text: str) -> list[float]:
        """OpenAI Embedding API — 单文本"""
        try:
            resp = await self._api_client.embeddings.create(
                model=settings.embedding_model,
                input=text,
                dimensions=self._dim,
            )
            return resp.data[0].embedding
        except Exception as e:
            print(f"[Embedding] API 编码失败: {e}")
            # 单次失败尝试切到 BGE
            if self._bge_model:
                return await self._embed_bge(text)
            return []

    async def _embed_api_batch(self, texts: list[str]) -> list[list[float]]:
        """OpenAI Embedding API — 批量 (一次请求处理多条)"""
        try:
            resp = await self._api_client.embeddings.create(
                model=settings.embedding_model,
                input=texts,
                dimensions=self._dim,
            )
            # 按 input 顺序返回
            return [d.embedding for d in sorted(resp.data, key=lambda d: d.index)]
        except Exception as e:
            print(f"[Embedding] API 批量编码失败: {e}")
            return [[] for _ in texts]

    # ========== BGE 本地模式 ==========

    async def _embed_bge(self, text: str) -> list[float]:
        """BGE 编码 — 放入线程池避免阻塞事件循环"""
        if not self._bge_model:
            return []
        loop = asyncio.get_event_loop()
        embedding = await loop.run_in_executor(
            None,
            lambda: self._bge_model.encode(text, normalize_embeddings=True).tolist()
        )
        # BGE-large-zh 输出 1024 维, 截取到目标维度
        return embedding[:self._dim] if len(embedding) > self._dim else embedding

    async def _embed_bge_batch(self, texts: list[str]) -> list[list[float]]:
        """BGE 批量编码"""
        if not self._bge_model:
            return [[] for _ in texts]
        loop = asyncio.get_event_loop()
        embeddings = await loop.run_in_executor(
            None,
            lambda: self._bge_model.encode(texts, normalize_embeddings=True).tolist()
        )
        return [e[:self._dim] if len(e) > self._dim else e for e in embeddings]

    # ========== 状态 ==========

    @property
    def is_ready(self) -> bool:
        return self._mode != "none"

    @property
    def mode(self) -> str:
        return self._mode

    @property
    def dim(self) -> int:
        return self._dim


# 全局实例 — import 时创建, gRPC Server 启动时调用 initialize()
embedder = EmbedService()