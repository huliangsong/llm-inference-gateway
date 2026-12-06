"""质量评估 gRPC 服务实现"""

import grpc
from services import evaluation_pb2, evaluation_pb2_grpc
from agents.evaluator_agent import invoke_evaluation


class EvaluationService(evaluation_pb2_grpc.EvaluationServiceServicer):
    """质量评估服务：LangGraph Agent 四维度自动评分"""

    async def Evaluate(self, request: evaluation_pb2.EvaluateRequest, context: grpc.aio.ServicerContext):
        print(f"[Eval] Evaluate: {request.request_id}")

        # 转换 proto → agent 输入
        history = [
            {"role": m.role, "content": m.content}
            for m in request.history
        ]

        # 调用 LangGraph Agent
        result = await invoke_evaluation(
            request_id=request.request_id,
            query=request.query,
            response=request.response,
            model=request.model,
            history=history,
        )

        print(
            f"[Eval] {request.request_id} → "
            f"total={result['total_score']:.0f} grade={result['grade']} "
            f"action={result['action']}"
        )

        return evaluation_pb2.EvaluateResponse(
            total_score=result["total_score"],
            accuracy_score=result["accuracy_score"],
            relevance_score=result["relevance_score"],
            safety_score=result["safety_score"],
            format_score=result["format_score"],
            grade=result["grade"],
            action=result["action"],
            suggestion=result["suggestion"],
            needs_retry=result["needs_retry"],
            recommended_retry_model=result["recommended_retry_model"],
        )