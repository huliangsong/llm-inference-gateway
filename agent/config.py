"""
Agent 统一配置 — 所有环境变量在一个地方读取

企业级做法:
  • 不在代码里散落 os.getenv() — 全部集中到此模块
  • dataclass + default_factory: 启动时求值一次, 零运行时开销
  • 加新参数: 只加一个 field, 不需要 grep 全项目改字符串

使用:
  from config import settings
  client = AsyncOpenAI(api_key=settings.llm_api_key, base_url=settings.llm_base_url)
"""

import os
from dataclasses import dataclass, field


@dataclass
class Settings:
    """Agent 全局配置"""

    # ========== LLM API (缓存二次确认 + 质量评估) ==========
    # 顺序: DEEPSEEK_API_KEY → OPENAI_API_KEY → 空 (没配就不调 LLM, 降级)
    llm_api_key: str = field(default_factory=lambda: os.getenv(
        "DEEPSEEK_API_KEY", os.getenv("OPENAI_API_KEY", "")
    ))
    llm_base_url: str = field(default_factory=lambda: os.getenv(
        "DEEPSEEK_BASE_URL", "https://api.deepseek.com/v1"
    ))
    llm_model: str = field(default_factory=lambda: os.getenv(
        "LLM_MODEL", "deepseek-chat"
    ))

    # ========== Embedding (语义缓存的向量化引擎) ==========
    # 优先级: EMBEDDING_API_KEY → DEEPSEEK_API_KEY → OPENAI_API_KEY → 本地 BGE
    # 推荐: text-embedding-3-small (512维, $0.02/1M tokens, DeepSeek 目前无 Embedding API)
    embedding_api_key: str = field(default_factory=lambda: os.getenv(
        "EMBEDDING_API_KEY",
        os.getenv("DEEPSEEK_API_KEY", os.getenv("OPENAI_API_KEY", ""))
    ))
    embedding_base_url: str = field(default_factory=lambda: os.getenv(
        "EMBEDDING_BASE_URL", "https://api.openai.com/v1"
    ))
    embedding_model: str = field(default_factory=lambda: os.getenv(
        "EMBEDDING_MODEL", "text-embedding-3-small"
    ))
    embedding_dim: int = field(default_factory=lambda: int(os.getenv(
        "EMBEDDING_DIM", "1024"  # BGE-large-zh 原生 1024 维, text-embedding-3-small 支持到 3072
    )))

    # ========== gRPC Server ==========
    grpc_host: str = field(default_factory=lambda: os.getenv("GRPC_HOST", "0.0.0.0"))
    grpc_port: int = field(default_factory=lambda: int(os.getenv("GRPC_PORT", "50051")))

    # ========== Milvus ==========
    milvus_host: str = field(default_factory=lambda: os.getenv("MILVUS_HOST", "127.0.0.1"))
    milvus_port: int = field(default_factory=lambda: int(os.getenv("MILVUS_PORT", "19530")))
    milvus_collection: str = field(default_factory=lambda: os.getenv("MILVUS_COLLECTION", "llm_cache"))

    # ========== RabbitMQ ==========
    rabbitmq_url: str = field(default_factory=lambda: os.getenv(
        "RABBITMQ_URL", "amqp://guest:guest@127.0.0.1:5672/"
    ))

    # ========== 缓存版本 ==========
    # 缓存版本标签 — 模型升级/答案变化时, 改这个值使所有旧缓存失效
    # 写入: Milvus 每条记录带 cache_version, 查询: 只匹配同版本的记录
    cache_version: str = field(default_factory=lambda: os.getenv("CACHE_VERSION", "v1"))

    # ========== 日志 ==========
    log_level: str = field(default_factory=lambda: os.getenv("LOG_LEVEL", "INFO"))

    # ========== 便捷属性 ==========

    @property
    def llm_configured(self) -> bool:
        return bool(self.llm_api_key)

    @property
    def embedding_configured(self) -> bool:
        return bool(self.embedding_api_key)


# 全局单例
settings = Settings()