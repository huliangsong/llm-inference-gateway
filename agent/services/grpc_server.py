"""gRPC Server 启动管理器"""

import asyncio
import grpc

from embedding import embedder, milvus
from services import (
    cache_pb2_grpc,
    evaluation_pb2_grpc,
    router_pb2_grpc,
)
from services.rabbitmq_client import rabbitmq
from services.router_service import RouterService
from services.cache_service import CacheService
from services.evaluation_service import EvaluationService
from services.task_worker import TaskWorker


class GRPCServer:
    """gRPC AsyncIO 服务器：注册 3 个智能 Agent 服务 + 后台维护任务"""

    def __init__(self, host: str = "0.0.0.0", port: int = 50051):
        self.host = host
        self.port = port
        self.server = grpc.aio.server()
        self._cleanup_task: asyncio.Task | None = None
        self._register_services()

    def _register_services(self):
        """注册所有 gRPC 服务"""
        router_pb2_grpc.add_RouterServiceServicer_to_server(
            RouterService(), self.server
        )
        cache_pb2_grpc.add_CacheServiceServicer_to_server(
            CacheService(), self.server
        )
        evaluation_pb2_grpc.add_EvaluationServiceServicer_to_server(
            EvaluationService(), self.server
        )

    async def start(self):
        """启动 gRPC 服务器 + 后台维护"""
        addr = f"{self.host}:{self.port}"
        self.server.add_insecure_port(addr)
        await self.server.start()
        print(f"[gRPC Server] 已启动: {addr}")
        print(f"[gRPC Server] 已注册服务: RouterService, CacheService, EvaluationService")

        # 初始化 Embedding (API 优先 → BGE 兜底)
        await embedder.initialize()

        # 初始化 Milvus
        milvus.connect()

        # 初始化 RabbitMQ + 启动 TaskWorker
        rabbitmq.connect()
        worker = TaskWorker(rabbitmq)
        worker.start()

        # 启动后台清理任务（每小时清理过期缓存）
        self._cleanup_task = asyncio.create_task(self._cleanup_loop())
        print("[gRPC Server] 后台维护: TTL清理(1h) 已启动")

    async def _cleanup_loop(self):
        """后台定期清理过期缓存（每小时）"""
        while True:
            await asyncio.sleep(3600)  # 1 小时
            try:
                milvus.delete_expired(ttl_seconds=604800)  # 7 天 TTL
            except Exception as e:
                print(f"[Maintenance] TTL 清理异常: {e}")

    async def wait(self):
        """等待服务器终止"""
        await self.server.wait_for_termination()

    async def stop(self, grace: int = 5):
        """优雅关闭"""
        print(f"[gRPC Server] 正在关闭...")
        if self._cleanup_task:
            self._cleanup_task.cancel()
        await self.server.stop(grace)