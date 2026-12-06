"""
LLM Gateway - Python Agent 服务入口

启动 gRPC Server → 智能路由、语义缓存、质量评估（端口 50051）
"""

import asyncio
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent))

from services.grpc_server import GRPCServer


async def main():
    """启动 gRPC 服务"""
    grpc_srv = GRPCServer(host="0.0.0.0", port=50051)
    await grpc_srv.start()
    await grpc_srv.wait()


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        print("\n[Agent Service] 收到退出信号，关闭中...")