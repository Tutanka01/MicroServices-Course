"""
AMQP consumer skeleton for the Campaign Analysis Worker.

Implements:
- Agreement D3: Echo the incoming `run` field in all outgoing messages when provided.
- Agreement D5: Immediately publish `campaign.task.started` with the current `attempt`
  before starting LLM/file processing.
"""

from __future__ import annotations

import json
import uuid
from datetime import datetime, timezone
from typing import Any

import aio_pika
from aio_pika.abc import (
    AbstractChannel,
    AbstractIncomingMessage,
    AbstractQueue,
    AbstractRobustConnection,
)
import structlog

from src.queue_config import ANALYSIS_QUEUE, RESULTS_QUEUE

logger = structlog.get_logger(__name__)


class AnalysisConsumer:
    """Consumes brief analysis tasks from RabbitMQ and publishes lifecycle events."""

    def __init__(self, rabbitmq_url: str, prefetch_count: int = 1) -> None:
        self.rabbitmq_url = rabbitmq_url
        self.prefetch_count = prefetch_count
        self._connection: AbstractRobustConnection | None = None
        self._channel: AbstractChannel | None = None
        self._queue: AbstractQueue | None = None

    async def connect(self) -> None:
        """Establish a robust AMQP connection and passively verify the input queue."""
        logger.info("rabbitmq_connecting", queue=ANALYSIS_QUEUE)
        self._connection = await aio_pika.connect_robust(self.rabbitmq_url)
        self._channel = await self._connection.channel()
        await self._channel.set_qos(prefetch_count=self.prefetch_count)

        # Passive declare: queues are pre-provisioned via message-broker/definitions.json
        # and worker users have configure permission set to ^$.
        self._queue = await self._channel.declare_queue(ANALYSIS_QUEUE, passive=True)
        logger.info("rabbitmq_connected", queue=ANALYSIS_QUEUE)

    async def start(self) -> None:
        """Start consuming messages from the campaign.analysis queue."""
        if self._queue is None:
            await self.connect()
        assert self._queue is not None

        await self._queue.consume(self._on_message)
        logger.info("consumer_started", queue=ANALYSIS_QUEUE)

    async def close(self) -> None:
        """Gracefully close the AMQP connection."""
        if self._connection and not self._connection.is_closed:
            await self._connection.close()
            logger.info("rabbitmq_disconnected")

    async def publish_task_started(
        self,
        payload: dict[str, Any],
        attempt: int,
        run_id: str | None,
    ) -> None:
        """Publish a `campaign.task.started` event to `campaign.results` (Agreement D5)."""
        assert self._channel is not None

        event: dict[str, Any] = {
            "messageId": f"msg_{uuid.uuid4().hex}",
            "messageType": "campaign.task.started",
            "jobId": payload.get("jobId"),
            "taskId": payload.get("taskId"),
            "taskType": "BRIEF_ANALYSIS",
            "status": "STARTED",
            "attempt": attempt,
            "correlationId": payload.get("correlationId"),
            "timestamp": datetime.now(timezone.utc).isoformat(),
        }

        # Agreement D3: echo `run` when supplied by Campaign Manager
        if run_id is not None:
            event["run"] = run_id

        amqp_message = aio_pika.Message(
            body=json.dumps(event).encode("utf-8"),
            content_type="application/json",
            delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
            correlation_id=payload.get("correlationId"),
            message_id=event["messageId"],
        )

        await self._channel.default_exchange.publish(
            amqp_message,
            routing_key=RESULTS_QUEUE,
            mandatory=True,
        )

        logger.info(
            "task_started_published",
            job_id=event["jobId"],
            task_id=event["taskId"],
            attempt=attempt,
            run=run_id,
            target_queue=RESULTS_QUEUE,
        )

    async def _on_message(self, message: AbstractIncomingMessage) -> None:
        """Handle a single incoming task message from `campaign.analysis`."""
        try:
            payload: dict[str, Any] = json.loads(message.body.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            logger.error("invalid_json_message", error=str(exc))
            # Reject without requeue so RabbitMQ routes malformed payloads to DLQ
            await message.reject(requeue=False)
            return

        attempt = self._extract_attempt(payload, message)
        run_id = payload.get("run")

        log = logger.bind(
            job_id=payload.get("jobId"),
            task_id=payload.get("taskId"),
            correlation_id=payload.get("correlationId"),
            attempt=attempt,
            run=run_id,
        )
        log.info("task_received")

        try:
            # Agreement D5: announce work start immediately before heavy processing
            await self.publish_task_started(payload=payload, attempt=attempt, run_id=run_id)

            # Placeholder for Commits 4-6 (LLM call, File Service upload, result publish)
            await self._process_brief(payload=payload, attempt=attempt, run_id=run_id)

            await message.ack()
            log.info("task_acknowledged")
        except Exception as exc:
            log.exception("task_processing_error", error=str(exc))
            # Temporary handling until Commit 4 wires up the campaign.retry exchange
            await message.nack(requeue=False)

    async def _process_brief(
        self,
        payload: dict[str, Any],
        attempt: int,
        run_id: str | None,
    ) -> None:
        """Placeholder for brief analysis workflow (implemented in Commits 4, 5, and 6)."""
        logger.info(
            "brief_processing_placeholder",
            job_id=payload.get("jobId"),
            task_id=payload.get("taskId"),
            attempt=attempt,
            run=run_id,
        )

    @staticmethod
    def _extract_attempt(payload: dict[str, Any], message: AbstractIncomingMessage) -> int:
        """Extract 1-based attempt count from payload or AMQP headers."""
        raw_attempt = payload.get("attempt")
        if raw_attempt is None and message.headers:
            raw_attempt = message.headers.get("attempt")
        try:
            attempt = int(raw_attempt) if raw_attempt is not None else 1
            return max(1, attempt)
        except (TypeError, ValueError):
            return 1