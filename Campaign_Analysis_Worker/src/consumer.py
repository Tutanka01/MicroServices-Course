"""
AMQP consumer for the Campaign Analysis Worker.

Implements:
- Agreement CM-D1: Passive declarations and retry routing via `campaign.retry`.
- Agreement D3: Echo the incoming `run` field in all outgoing messages when provided.
- Agreement D5: Immediately publish `campaign.task.started` with the current `attempt`
  before starting LLM/file processing.
- Agreement D6: Include `taskType: "BRIEF_ANALYSIS"` in result events.
"""

from __future__ import annotations

import json
import uuid
from datetime import datetime, timezone
from typing import Any

import aio_pika
from aio_pika.abc import (
    AbstractChannel,
    AbstractExchange,
    AbstractIncomingMessage,
    AbstractQueue,
    AbstractRobustConnection,
)
import structlog

from src.file_service_client import FileServiceClient
from src.llm_client import LLMClient
from src.queue_config import (
    ANALYSIS_QUEUE,
    RESULTS_QUEUE,
    RETRY_EXCHANGE,
    RETRY_HEADER_NAME,
    get_retry_delay_for_attempt,
)
from src.result_builder import build_task_succeeded_event

logger = structlog.get_logger(__name__)


class AnalysisConsumer:
    """Consumes brief analysis tasks from RabbitMQ and publishes lifecycle events."""

    def __init__(
        self,
        rabbitmq_url: str,
        llm_client: LLMClient,
        file_service_client: FileServiceClient,
        prefetch_count: int = 1,
    ) -> None:
        self.rabbitmq_url = rabbitmq_url
        self._llm_client = llm_client
        self._file_service_client = file_service_client
        self.prefetch_count = prefetch_count
        self._connection: AbstractRobustConnection | None = None
        self._channel: AbstractChannel | None = None
        self._queue: AbstractQueue | None = None
        self._retry_exchange: AbstractExchange | None = None

    async def connect(self) -> None:
        """Establish a robust AMQP connection and passively verify queue and retry exchange."""
        logger.info("rabbitmq_connecting", queue=ANALYSIS_QUEUE)
        self._connection = await aio_pika.connect_robust(self.rabbitmq_url)
        self._channel = await self._connection.channel()
        await self._channel.set_qos(prefetch_count=self.prefetch_count)

        # Passive declares: broker topology is pre-provisioned via message-broker/definitions.json
        # and worker users have configure permission set to ^$.
        self._queue = await self._channel.declare_queue(ANALYSIS_QUEUE, passive=True)
        self._retry_exchange = await self._channel.declare_exchange(
            RETRY_EXCHANGE,
            aio_pika.ExchangeType.HEADERS,
            passive=True,
        )
        logger.info(
            "rabbitmq_connected",
            queue=ANALYSIS_QUEUE,
            retry_exchange=RETRY_EXCHANGE,
        )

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

        await self._publish_to_results(event=event, correlation_id=payload.get("correlationId"))

        logger.info(
            "task_started_published",
            job_id=event["jobId"],
            task_id=event["taskId"],
            attempt=attempt,
            run=run_id,
            target_queue=RESULTS_QUEUE,
        )

    async def publish_task_succeeded(
        self,
        payload: dict[str, Any],
        attempt: int,
        run_id: str | None,
        analysis_file_id: str,
        analysis_result: dict[str, Any],
    ) -> dict[str, Any]:
        """Publish `campaign.task.succeeded` with `analysisFileId` and compact `summary`."""
        event = build_task_succeeded_event(
            payload=payload,
            attempt=attempt,
            run_id=run_id,
            analysis_file_id=analysis_file_id,
            analysis_result=analysis_result,
        )

        await self._publish_to_results(event=event, correlation_id=payload.get("correlationId"))

        logger.info(
            "task_succeeded_published",
            job_id=event["jobId"],
            task_id=event["taskId"],
            attempt=attempt,
            run=run_id,
            analysis_file_id=analysis_file_id,
            target_queue=RESULTS_QUEUE,
        )
        return event

    async def publish_task_failed(
        self,
        payload: dict[str, Any],
        attempt: int,
        run_id: str | None,
        error_message: str,
    ) -> None:
        """Publish a terminal `campaign.task.failed` event when retries are exhausted."""
        event: dict[str, Any] = {
            "messageId": f"msg_{uuid.uuid4().hex}",
            "messageType": "campaign.task.failed",
            "jobId": payload.get("jobId"),
            "taskId": payload.get("taskId"),
            "taskType": "BRIEF_ANALYSIS",
            "status": "FAILED",
            "attempt": attempt,
            "correlationId": payload.get("correlationId"),
            "error": error_message,
            "timestamp": datetime.now(timezone.utc).isoformat(),
        }

        if run_id is not None:
            event["run"] = run_id

        await self._publish_to_results(event=event, correlation_id=payload.get("correlationId"))

        logger.warning(
            "task_failed_published",
            job_id=event["jobId"],
            task_id=event["taskId"],
            attempt=attempt,
            run=run_id,
            target_queue=RESULTS_QUEUE,
        )

    async def _publish_to_results(
        self,
        event: dict[str, Any],
        correlation_id: str | None,
    ) -> None:
        """Publish a persistent JSON event directly to `campaign.results`."""
        assert self._channel is not None

        amqp_message = aio_pika.Message(
            body=json.dumps(event).encode("utf-8"),
            content_type="application/json",
            delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
            correlation_id=correlation_id,
            message_id=event["messageId"],
        )

        await self._channel.default_exchange.publish(
            amqp_message,
            routing_key=RESULTS_QUEUE,
            mandatory=True,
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

            # Call the simulated LLM API through the circuit breaker
            analysis_result = await self._process_brief(
                payload=payload,
                attempt=attempt,
                run_id=run_id,
            )

            # Persist the full analysis JSON in the File Service
            analysis_file_id = await self._file_service_client.store_analysis(
                payload=payload,
                analysis_result=analysis_result,
            )

            # Publish final `campaign.task.succeeded` event with `analysisFileId` and compact summary
            await self.publish_task_succeeded(
                payload=payload,
                attempt=attempt,
                run_id=run_id,
                analysis_file_id=analysis_file_id,
                analysis_result=analysis_result,
            )

            await message.ack()
            log.info("task_acknowledged")
        except Exception as exc:
            log.exception("task_processing_error", error=str(exc))
            await self._handle_failure(
                message=message,
                payload=payload,
                attempt=attempt,
                run_id=run_id,
                error=exc,
            )

    async def _process_brief(
        self,
        payload: dict[str, Any],
        attempt: int,
        run_id: str | None,
    ) -> dict[str, Any]:
        """Analyze the campaign brief via the LLM client."""
        return await self._llm_client.analyze_brief(payload)

    async def _handle_failure(
        self,
        message: AbstractIncomingMessage,
        payload: dict[str, Any],
        attempt: int,
        run_id: str | None,
        error: Exception,
    ) -> None:
        """Route failed tasks to `campaign.retry` or to DLQ when retries are exhausted."""
        retry_delay = get_retry_delay_for_attempt(attempt)

        if retry_delay is not None and self._retry_exchange is not None:
            next_attempt = attempt + 1
            retry_payload = dict(payload)
            retry_payload["attempt"] = next_attempt

            retry_message = aio_pika.Message(
                body=json.dumps(retry_payload).encode("utf-8"),
                content_type="application/json",
                delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
                correlation_id=payload.get("correlationId"),
                headers={
                    RETRY_HEADER_NAME: retry_delay,
                    "attempt": next_attempt,
                },
            )

            try:
                # Publish to `campaign.retry` with routing_key = original queue name so TTL
                # expiration dead-letters the message back to `campaign.analysis`.
                await self._retry_exchange.publish(
                    retry_message,
                    routing_key=ANALYSIS_QUEUE,
                    mandatory=True,
                )
                await message.ack()
                logger.warning(
                    "task_scheduled_for_retry",
                    job_id=payload.get("jobId"),
                    task_id=payload.get("taskId"),
                    failed_attempt=attempt,
                    next_attempt=next_attempt,
                    retry_delay=retry_delay,
                    run=run_id,
                )
                return
            except Exception as publish_exc:
                logger.exception(
                    "retry_publish_failed_routing_to_dlq",
                    error=str(publish_exc),
                )
                await message.nack(requeue=False)
                return

        # Retries exhausted: notify Campaign Manager and dead-letter the original message
        try:
            await self.publish_task_failed(
                payload=payload,
                attempt=attempt,
                run_id=run_id,
                error_message=str(error),
            )
        except Exception as publish_exc:
            logger.exception("task_failed_event_publish_error", error=str(publish_exc))

        await message.nack(requeue=False)
        logger.error(
            "task_retries_exhausted_sent_to_dlq",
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