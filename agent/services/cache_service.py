"""语义缓存 gRPC 服务实现"""

import grpc
from services import cache_pb2, cache_pb2_grpc
from agents.cache_agent import invoke_cache, store_cache


class CacheService(cache_pb2_grpc.CacheServiceServicer):
    """语义缓存服务：LangGraph Agent 驱动向量相似度检索"""

    async def CheckCache(self, request: cache_pb2.CacheRequest, context: grpc.aio.ServicerContext):
        print(f"[Cache] CheckCache: {request.request_id}")

        # 转换 proto → agent 输入
        messages = [
            {"role": m.role, "content": m.content}
            for m in request.messages
        ]

        # 调用 LangGraph Agent
        result = await invoke_cache(
            
            request_id=request.request_id,
            query=request.query,
            messages=messages,
        )

        print(
            f"[Cache] {request.request_id} → "
            f"hit={result['hit']} decision={result['decision']} "
            f"sim={result['similarity']:.3f}"
        )

        return cache_pb2.CacheResponse(
            hit=result["hit"],
            cached_response=result["cached_response"],
            similarity=result["similarity"],
            decision=result["decision"],
            verify_needed=result["verify_needed"],
        )

    async def BatchCheck(self, request_iterator, context: grpc.aio.ServicerContext):
        """批量检查缓存（流式 gRPC）"""
        async for request in request_iterator:
            result = await invoke_cache(
                request_id=request.request_id,
                query=request.query,
                messages=[{"role": m.role, "content": m.content} for m in request.messages],
            )
            yield cache_pb2.CacheResponse(
                hit=result["hit"],
                cached_response=result["cached_response"],
                similarity=result["similarity"],
                decision=result["decision"],
                verify_needed=result["verify_needed"],
            )

    async def StoreCache(self, request: cache_pb2.StoreRequest, context: grpc.aio.ServicerContext):
        print(f"[Cache] StoreCache: {request.request_id}")

        success = await store_cache(
            query=request.query,
            response=request.response,
            model=request.model,
        )

        return cache_pb2.StoreResponse(success=success, cache_id=request.request_id)