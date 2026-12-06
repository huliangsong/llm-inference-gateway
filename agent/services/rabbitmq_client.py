"""
RabbitMQ 消息队列客户端

队列设计：
  llm.async.task    → 异步推理任务（Go Gateway → Python Worker）
  llm.log.event     → 日志事件流（→ 消费者批量写 MySQL）
  llm.cache.sync    → 缓存同步事件（→ 通知缓存更新）
  llm.dlq           → 死信队列（失败重试 3 次后进入）
"""

import json
import threading
from typing import Callable, Optional

import pika
from pika.exceptions import AMQPConnectionError

# 队列名称常量
QUEUE_ASYNC_TASK = "llm.async.task"
QUEUE_LOG_EVENT = "llm.log.event"
QUEUE_CACHE_SYNC = "llm.cache.sync"
QUEUE_DEAD_LETTER = "llm.dlq"

EXCHANGE_NAME = "llm_gateway_events"


class RabbitMQClient:
    """RabbitMQ 连接 + 发布/消费"""

    def __init__(
        self,
        url: str = "amqp://guest:guest@127.0.0.1:5672/",
    ):
        self.url = url
        self._connection: Optional[pika.BlockingConnection] = None
        self._channel: Optional[pika.adapters.blocking_connection.BlockingChannel] = None
        self._connected = False

    # ========== 连接 ==========

    def connect(self) -> bool:
        """连接 RabbitMQ 并声明队列"""
        try:
            self._connection = pika.BlockingConnection(pika.URLParameters(self.url))
            self._channel = self._connection.channel()
            self._connected = True

            # 声明 Exchange（topic 类型，支持灵活路由）
            self._channel.exchange_declare(
                exchange=EXCHANGE_NAME,
                exchange_type="topic",
                durable=True,
            )

            # 声明队列
            self._declare_queue(QUEUE_ASYNC_TASK)
            self._declare_queue(QUEUE_LOG_EVENT)
            self._declare_queue(QUEUE_CACHE_SYNC)

            # 声明死信队列
            self._channel.queue_declare(
                queue=QUEUE_DEAD_LETTER,
                durable=True,
            )

            print(f"[RabbitMQ] 已连接, 队列: {QUEUE_ASYNC_TASK}, {QUEUE_LOG_EVENT}, {QUEUE_CACHE_SYNC}, {QUEUE_DEAD_LETTER}")
            return True
        except AMQPConnectionError as e:
            print(f"[RabbitMQ] 连接失败: {e}")
            self._connected = False
            return False
        except Exception as e:
            print(f"[RabbitMQ] 初始化失败: {e}")
            self._connected = False
            return False

    def _declare_queue(self, name: str):
        """声明队列（绑定到 Exchange，支持死信）"""
        args = {
            "x-dead-letter-exchange": EXCHANGE_NAME,
            "x-dead-letter-routing-key": QUEUE_DEAD_LETTER,
        }
        self._channel.queue_declare(queue=name, durable=True, arguments=args)
        self._channel.queue_bind(
            exchange=EXCHANGE_NAME,
            queue=name,
            routing_key=name,
        )

    @property
    def is_connected(self) -> bool:
        return self._connected and self._channel is not None

    # ========== 发布 ==========

    def publish(self, queue: str, message: dict):
        """
        发布消息到指定队列

        Args:
            queue: 队列名（QUEUE_ASYNC_TASK / QUEUE_LOG_EVENT / QUEUE_CACHE_SYNC）
            message: 消息体（dict，自动序列化为 JSON）
        """
        if not self.is_connected:
            print(f"[RabbitMQ] 未连接，消息丢弃: {queue}")
            return

        try:
            body = json.dumps(message, ensure_ascii=False)
            self._channel.basic_publish(
                exchange=EXCHANGE_NAME,
                routing_key=queue,
                body=body,
                properties=pika.BasicProperties(
                    delivery_mode=2,          # 持久化
                    content_type="application/json",
                ),
            )
        except Exception as e:
            print(f"[RabbitMQ] 发布失败: {e}")

    def publish_task(self, task_id: str, user_id: int, model: str, messages: list[dict]):
        """发布异步推理任务"""
        self.publish(QUEUE_ASYNC_TASK, {
            "task_id": task_id,
            "user_id": user_id,
            "model": model,
            "messages": messages,
        })

    def publish_log(self, event: dict):
        """发布日志事件"""
        self.publish(QUEUE_LOG_EVENT, event)

    def publish_cache_sync(self, cache_event: dict):
        """发布缓存同步事件"""
        self.publish(QUEUE_CACHE_SYNC, cache_event)

    # ========== 消费 ==========

    def consume(
        self,
        queue: str,
        callback: Callable[[dict], None],
        prefetch_count: int = 1,
    ):
        """
        消费消息（阻塞，必须在独立线程运行）

        Args:
            queue: 队列名
            callback: 消息处理函数，接收 dict
            prefetch_count: 每次预取消息数（1 = 公平分发）
        """
        if not self.is_connected:
            return

        self._channel.basic_qos(prefetch_count=prefetch_count)

        def on_message(ch, method, properties, body):
            try:
                message = json.loads(body)
                callback(message)
                ch.basic_ack(delivery_tag=method.delivery_tag)
            except json.JSONDecodeError:
                print(f"[RabbitMQ] 消息格式错误: {body[:100]}")
                ch.basic_nack(delivery_tag=method.delivery_tag, requeue=False)
            except Exception as e:
                print(f"[RabbitMQ] 消息处理异常: {e}")
                # 只重试不重新入队（避免死循环）
                ch.basic_nack(delivery_tag=method.delivery_tag, requeue=False)

        self._channel.basic_consume(
            queue=queue,
            on_message_callback=on_message,
            auto_ack=False,
        )

        print(f"[RabbitMQ] 开始消费: {queue}")
        self._channel.start_consuming()

    def close(self):
        """关闭连接"""
        if self._connection and self._connection.is_open:
            self._connection.close()
            self._connected = False
            print("[RabbitMQ] 已断开")


# 全局实例
rabbitmq = RabbitMQClient()