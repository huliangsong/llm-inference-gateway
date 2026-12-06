"""
Milvus 向量数据库客户端（pymilvus 新版 API）

Collection Schema:
  id (int64 PK) | question (varchar) | response (varchar) |
  embedding (float[768]) | model (varchar) | created_at (int64)

Index: HNSW (Cosine)
"""

import sys
import time
from pathlib import Path
from typing import Optional

sys.path.insert(0, str(Path(__file__).parent.parent))

from config import settings
from pymilvus import MilvusClient as PymilvusClient, DataType


class MilvusClient:
    """Milvus 向量数据库封装"""

    def __init__(self):
        self._uri = f"http://{settings.milvus_host}:{settings.milvus_port}"
        self._collection = settings.milvus_collection
        self._dim = settings.embedding_dim
        self._client: Optional[PymilvusClient] = None
        self._connected = False

    # ========== 连接 ==========

    def connect(self) -> bool:
        """连接 Milvus 并确保 Collection 存在"""
        try:
            self._client = PymilvusClient(uri=self._uri, timeout=10)
            self._client.list_collections()
            self._connected = True
            print(f"[Milvus] 已连接 {self._uri}")

            self._ensure_collection()
            return True
        except Exception as e:
            print(f"[Milvus] 连接失败: {e}")
            self._connected = False
            self._client = None
            return False

    @property
    def is_connected(self) -> bool:
        return self._connected and self._client is not None

    # ========== Collection 管理 ==========

    def _ensure_collection(self):
        """创建或验证 Collection"""
        if self._client is None:
            return

        if self._client.has_collection(self._collection):
            try:
                # 尝试加载
                self._client.load_collection(self._collection)
                stats = self._client.get_collection_stats(self._collection)
                count = stats.get("row_count", 0)
                print(f"[Milvus] Collection '{self._collection}' 已加载 (entities={count})")
                return
            except Exception:
                # 旧的 Collection 有问题 → 删除重建
                print(f"[Milvus] 旧 Collection 异常，删除重建...")
                self._client.drop_collection(self._collection)

        self._create_collection()

    def _create_collection(self):
        """创建 Collection + HNSW 索引"""
        if self._client is None:
            return

        # Schema
        schema = self._client.create_schema(
            auto_id=True,
            enable_dynamic_field=False,
        )
        schema.add_field("id", DataType.INT64, is_primary=True)
        schema.add_field("question", DataType.VARCHAR, max_length=2048)
        schema.add_field("response", DataType.VARCHAR, max_length=8192)
        schema.add_field("embedding", DataType.FLOAT_VECTOR, dim=self._dim)
        schema.add_field("model", DataType.VARCHAR, max_length=100)
        schema.add_field("cache_version", DataType.VARCHAR, max_length=20)
        schema.add_field("created_at", DataType.INT64)

        # 创建 Collection
        self._client.create_collection(
            collection_name=self._collection,
            schema=schema,
        )

        # HNSW 索引
        index_params = self._client.prepare_index_params()
        index_params.add_index(
            field_name="embedding",
            index_type="HNSW",
            metric_type="COSINE",
            params={"M": 16, "efConstruction": 200},
        )
        self._client.create_index(
            collection_name=self._collection,
            index_params=index_params,
        )

        # 加载
        self._client.load_collection(self._collection)
        print(f"[Milvus] Collection '{self._collection}' 已创建 (dim={self._dim}, index=HNSW)")

    # ========== 检索 ==========

    def search(
        self,
        embedding: list[float],
        top_k: int = 3,
    ) -> list[dict]:
        """
        向量相似度检索

        Returns:
            [{id, question, response, similarity, model, created_at}, ...]
        """
        if not self.is_connected:
            return []

        try:
            results = self._client.search(
                collection_name=self._collection,
                data=[embedding],
                anns_field="embedding",
                limit=top_k,
                search_params={"metric_type": "COSINE", "params": {"ef": 64}},
                output_fields=["question", "response", "model", "cache_version", "created_at"],
            )

            if not results or len(results[0]) == 0:
                return []

            return [
                {
                    "id": hit["id"],
                    "question": hit["entity"].get("question", ""),
                    "response": hit["entity"].get("response", ""),
                    "similarity": round(hit["distance"], 4),
                    "model": hit["entity"].get("model", ""),
                    "created_at": hit["entity"].get("created_at", 0),
                }
                for hit in results[0]
            ]

        except Exception as e:
            print(f"[Milvus] 检索失败: {e}")
            return []

    # ========== 写入 ==========

    def insert(
        self,
        question: str,
        response: str,
        embedding: list[float],
        model: str = "",
    ) -> bool:
        """写入缓存"""
        if not self.is_connected:
            return False

        try:
            self._client.insert(
                collection_name=self._collection,
                data=[{
                    "question": question,
                    "response": response,
                    "embedding": embedding,
                    "model": model,
                    "cache_version": settings.cache_version,
                    "created_at": int(time.time()),
                }],
            )
            return True
        except Exception as e:
            print(f"[Milvus] 写入失败: {e}")
            return False

    # ========== 维护 ==========

    def count(self) -> int:
        """缓存条目总数"""
        if self.is_connected:
            stats = self._client.get_collection_stats(self._collection)
            return stats.get("row_count", 0)
        return 0

    def delete_expired(self, ttl_seconds: int = 604800):
        """清理过期缓存（7 天）"""
        if not self.is_connected:
            return
        try:
            cutoff = int(time.time()) - ttl_seconds
            self._client.delete(
                collection_name=self._collection,
                filter=f"created_at < {cutoff}",
            )
            print(f"[Milvus] 清理过期缓存 (ttl={ttl_seconds}s)")
        except Exception as e:
            print(f"[Milvus] 清理失败: {e}")

    def touch(self, cache_id: int):
        """
        热点缓存续期：命中后刷新 created_at，避免被清理
        """
        if not self.is_connected:
            return
        try:
            self._client.upsert(
                collection_name=self._collection,
                data=[{
                    "id": cache_id,
                    "created_at": int(time.time()),
                }],
            )
        except Exception:
            pass  # 续期失败不影响主流程

    def close(self):
        """关闭连接"""
        if self._client:
            self._client.close()
            self._client = None
            self._connected = False


# 全局实例
milvus = MilvusClient()