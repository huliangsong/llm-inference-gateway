"""一键安装所有依赖"""

import subprocess
import sys
from pathlib import Path


def install():
    agent_dir = Path(__file__).parent
    deps = [
        # 数据校验
        "pydantic",
        # gRPC
        "grpcio",
        "grpcio-tools",
        "protobuf",
        # Agent 框架
        "langgraph",
        "langchain",
        "langchain-openai",
        # 向量数据库
        "pymilvus",
        "sentence-transformers",
        # 缓存 & 消息队列
        "redis",
        "pika",
        # HTTP 客户端
        "httpx",
        "openai",
        # 工具
        "python-dotenv",
        "structlog",
    ]

    pip = [sys.executable, "-m", "pip", "install", "-q"]

    for dep in deps:
        print(f"  installing {dep} ...", end=" ")
        result = subprocess.run(pip + [dep], capture_output=True, text=True)
        if result.returncode == 0:
            print("✅")
        else:
            print(f"❌ {result.stderr.strip()[:80]}")

    print("\n全部依赖安装完成")


if __name__ == "__main__":
    install()