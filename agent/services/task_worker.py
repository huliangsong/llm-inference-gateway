"""
异步任务 Worker — 消费 RabbitMQ 队列，执行 LLM 推理

处理流程：
  1. 从 llm.async.task 消费消息
  2. 调用路由 Agent 选模型
  3. 调用缓存 Agent 查缓存
  4. 调用 Provider（或模拟返回）
  5. 调用评估 Agent 评分
  6. 写入缓存 + 日志

运行方式：独立线程，与 gRPC Server 并行
"""

import json
import os
import threading
from datetime import datetime
from pathlib import Path

# 内存中存储任务结果（生产环境应写入 MySQL/Redis）
_task_results: dict[str, dict] = {}

# 任务结果存储文件（跨进程持久化）
_RESULTS_DIR = Path(__file__).parent.parent / "data" / "tasks"
_RESULTS_DIR.mkdir(parents=True, exist_ok=True)
_RESULTS_FILE = _RESULTS_DIR / "task_results.json"


def _load_results() -> dict[str, dict]:
    """从文件加载已有任务结果"""
    if _RESULTS_FILE.exists():
        try:
            return json.loads(_RESULTS_FILE.read_text(encoding="utf-8"))
        except (json.JSONDecodeError, IOError):
            pass
    return {}


def _save_results():
    """持久化任务结果到文件"""
    _RESULTS_FILE.write_text(
        json.dumps(_task_results, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )


# 启动时加载
_task_results = _load_results()


class TaskWorker:
    """异步任务消费者"""

    def __init__(self, rabbitmq_client):
        self.rabbitmq = rabbitmq_client
        self._thread: threading.Thread | None = None

    def start(self):
        """启动 Worker 线程"""
        if not self.rabbitmq.is_connected:
            print("[Worker] RabbitMQ 未连接，无法启动")
            return

        self._thread = threading.Thread(
            target=self._run,
            daemon=True,
            name="AsyncTaskWorker",
        )
        self._thread.start()
        print("[Worker] 异步任务 Worker 已启动")

    def _run(self):
        """消费死循环"""
        try:
            # 单独创建一个消费连接（pika 消费是阻塞的）
            self.rabbitmq.consume(
                queue="llm.async.task",
                callback=self._handle_task,
                prefetch_count=2,
            )
        except Exception as e:
            print(f"[Worker] 消费异常: {e}")

    def _handle_task(self, message: dict):
        """处理单个异步任务"""
        task_id = message.get("task_id", "")
        model = message.get("model", "deepseek-chat")
        messages = message.get("messages", [])
        user_id = message.get("user_id", 0)

        print(f"[Worker] 接收任务: {task_id} model={model}")

        # 更新状态 → running
        self._update_status(task_id, "running")

        try:
            # 1. 路由决策（如果没指定模型）
            if not model or model == "auto":
                from agents.router_agent import invoke_router
                route_result = _run_async(invoke_router(
                    request_id=task_id,
                    messages=messages,
                    budget=1.0,
                ))
                model = route_result.get("recommended_model", "deepseek-chat")
                self._update_status(task_id, "running", extra={
                    "routed_model": model,
                    "complexity": route_result.get("complexity"),
                })

            # 2. 查缓存
            from agents.cache_agent import invoke_cache
            cache_result = _run_async(invoke_cache(
                request_id=task_id,
                messages=messages,
            ))
            if cache_result.get("hit"):
                self._complete_task(task_id, cache_result["cached_response"], model, 0, 0, True)
                return

            # 3. 模拟 LLM 调用（生产环境调真实 Provider）
            # TODO: 集成 provider package 调用真实 LLM
            last_message = messages[-1]["content"] if messages else ""
            response = f"[异步任务] 已处理您的问题: {last_message[:50]}...\n\n"
            response += f"使用模型: {model}\n"
            response += f"处理时间: {datetime.now().isoformat()}\n"
            response += f"任务 ID: {task_id}"

            prompt_tokens = len(last_message) // 3
            completion_tokens = len(response) // 3

            # 4. 质量评估
            from agents.evaluator_agent import invoke_evaluation
            eval_result = _run_async(invoke_evaluation(
                request_id=task_id,
                query=last_message,
                response=response,
                model=model,
            ))
            eval_info = f"\n\n[质量评估: {eval_result.get('grade', '?')}级, 总分={eval_result.get('total_score', 0):.0f}]"

            # 5. 存入缓存
            from agents.cache_agent import store_cache
            _run_async(store_cache(
                query=last_message,
                response=response,
                model=model,
            ))

            # 6. 完成
            self._complete_task(
                task_id,
                response + eval_info,
                model,
                prompt_tokens,
                completion_tokens,
                False,
            )

        except Exception as e:
            self._update_status(task_id, "failed", extra={"error": str(e)})
            print(f"[Worker] 任务失败 {task_id}: {e}")

    def _update_status(self, task_id: str, status: str, extra: dict | None = None):
        """更新任务状态"""
        entry = _task_results.get(task_id, {
            "task_id": task_id,
            "status": status,
            "created_at": datetime.now().isoformat(),
        })
        entry["status"] = status
        entry["updated_at"] = datetime.now().isoformat()
        if extra:
            entry.update(extra)
        _task_results[task_id] = entry
        _save_results()

    def _complete_task(
        self,
        task_id: str,
        result: str,
        model: str,
        prompt_tokens: int,
        completion_tokens: int,
        cached: bool,
    ):
        """标记任务完成"""
        _task_results[task_id] = {
            "task_id": task_id,
            "status": "completed",
            "result": result,
            "model": model,
            "prompt_tokens": prompt_tokens,
            "completion_tokens": completion_tokens,
            "cached": cached,
            "created_at": _task_results.get(task_id, {}).get("created_at", datetime.now().isoformat()),
            "completed_at": datetime.now().isoformat(),
        }
        _save_results()
        print(f"[Worker] 任务完成: {task_id} cached={cached}")

    def stop(self):
        """停止 Worker"""
        print("[Worker] 已停止")


def get_task_result(task_id: str) -> dict | None:
    """查询任务结果"""
    return _task_results.get(task_id)


def _run_async(coro):
    """在同步函数中运行 async coroutine"""
    import asyncio
    try:
        loop = asyncio.get_event_loop()
        if loop.is_running():
            # 已有运行中的 loop，新建一个
            import concurrent.futures
            with concurrent.futures.ThreadPoolExecutor() as pool:
                future = pool.submit(asyncio.run, coro)
                return future.result(timeout=120)
        return loop.run_until_complete(coro)
    except RuntimeError:
        return asyncio.run(coro)