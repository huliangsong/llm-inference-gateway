"""智能路由 gRPC 服务实现"""

import grpc
from services import router_pb2, router_pb2_grpc
from agents.router_agent import invoke_router


class RouterService(router_pb2_grpc.RouterServiceServicer):
    """智能路由服务：LangGraph Agent 分析复杂度 + 多因子决策"""

    async def Route(self, request: router_pb2.RouteRequest, context: grpc.aio.ServicerContext):
        print(f"[Router] 收到请求: {request.request_id}")

        # 转换 proto → agent 输入
        messages = [
            {"role": m.role, "content": m.content}
            for m in request.messages
        ]

        # 调用 LangGraph Agent
        result = await invoke_router(
            request_id=request.request_id,
            messages=messages,
            budget=request.budget if request.budget > 0 else 1.0,
            preferred_provider=request.preferred_provider or "",
        )

        print(
            f"[Router] {request.request_id} → "
            f"complexity={result['complexity']} "
            f"model={result['recommended_model']} "
            f"confidence={result['confidence']:.0%}"
        )

        # 转换 agent 输出 → proto response
        return router_pb2.RouteResponse(
            recommended_model=result["recommended_model"],
            recommended_provider=result["recommended_provider"],
            confidence=result["confidence"],
            reason=result["reason"],
            complexity=result["complexity"],
            estimated_cost=result["estimated_cost"],
            estimated_tokens=500,  # 估算值，后续可精确计算
            alternatives=[
                router_pb2.ModelOption(
                    model=alt["model"],
                    provider=alt["provider"],
                    cost=alt["cost"],
                    priority=alt["priority"],
                )
                for alt in result["alternatives"]
            ],
        )