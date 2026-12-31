"""
AMQP consumer for the Campaign Analysis Worker.

Implements:
- Agreement CM-D1: Passive declarations, publishing results to the `campaign.results`
  fanout exchange, and scheduling retries via the `campaign.retry` headers exchange.
- Agreement D3: Echo the incoming `run` field in all outgoing messages.
- Agreement D5: Immediately publish `campaign.task.started` with the current `attempt`
  before starting File Service / LLM processing.
- Agreement D6: Read-only File Service access (`GET /internal/v1/files/{id}/content`);
  no analysis artifact is stored back in the File Service.
"""

from __future__ import annotations

import json
from typing import Any

import aio_pika
from aio_pika.abc import (
    AbstractChannel,
    AbstractExchange,
    AbstractIncomingMessage,
    AbstractQueue,
    AbstractRobustConnection,
)
import httpx
import pybreaker
import structlog

from src.errors import NonRetryableTaskError
from src.file_service_client import FileServiceClient
from src.llm_client import LLMClient
from src.queue_config import (
    ANALYSIS_QUEUE,
    RESULTS_EXCHANGE,
    RETRY_EXCHANGE,
    RETRY_HEADER_NAME,
    get_retry_delay_for_attempt,
)
from src.result_builder import (
    build_task_failed_event,
    build_task_started_event,
    build_task_succeeded_event,
)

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
        self._results_exchange: AbstractExchange | None = None

    async def connect(self) -> None:
        """Establish a robust AMQP connection and passively verify queue and exchanges."""
        logger.info("rabbitmq_connecting", queue=ANALYSIS_QUEUE)
        self._connection = await aio_pika.connect_robust(self.rabbitmq_url)
        # An unroutable retry or result must raise, or the task is acked and lost.
        self._channel = await self._connection.channel(on_return_raises=True)
        await self._channel.set_qos(prefetch_count=self.prefetch_count)

        # Passive declares: broker topology is pre-provisioned via message-broker/definitions.json
        # and worker users have configure permission set to ^$.
        self._queue = await self._channel.declare_queue(ANALYSIS_QUEUE, passive=True)
        self._retry_exchange = await self._channel.declare_exchange(
            RETRY_EXCHANGE,
            aio_pika.ExchangeType.HEADERS,
            passive=True,
        )
        self._results_exchange = await self._channel.declare_exchange(
            RESULTS_EXCHANGE,
            aio_pika.ExchangeType.FANOUT,
            passive=True,
        )
        logger.info(
            "rabbitmq_connected",
            queue=ANALYSIS_QUEUE,
            retry_exchange=RETRY_EXCHANGE,
            results_exchange=RESULTS_EXCHANGE,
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
        run_id: int | None,
    ) -> dict[str, Any]:
        """Publish a `campaign.task.started` event to `campaign.results` (Agreement D5)."""
        run = int(run_id) if run_id is not None else 1
        event = build_task_started_event(payload=payload, run=run, attempt=attempt)

        await self._publish_to_results(event=event, correlation_id=payload.get("correlationId"))

        logger.info(
            "task_started_published",
            job_id=event["jobId"],
            task_id=event["taskId"],
            attempt=attempt,
            run=run,
            target_exchange=RESULTS_EXCHANGE,
        )
        return event

    async def publish_task_succeeded(
        self,
        payload: dict[str, Any],
        attempt: int,
        run_id: int | None,
        analysis_result: dict[str, Any],
    ) -> dict[str, Any]:
        """Publish `campaign.task.succeeded` with structured `output.summary`."""
        event = build_task_succeeded_event(
            payload=payload,
            attempt=attempt,
            run_id=run_id,
            analysis_result=analysis_result,
        )

        await self._publish_to_results(event=event, correlation_id=payload.get("correlationId"))

        logger.info(
            "task_succeeded_published",
            job_id=event["jobId"],
            task_id=event["taskId"],
            attempt=attempt,
            run=event["run"],
            target_exchange=RESULTS_EXCHANGE,
        )
        return event

    async def publish_task_failed(
        self,
        payload: dict[str, Any],
        attempt: int,
        run_id: int | None,
        error_code: str,
        error_message: str,
        retryable: bool,
        retries_exhausted: bool,
    ) -> dict[str, Any]:
        """Publish a terminal `campaign.task.failed` event to `campaign.results`."""
        run = int(run_id) if run_id is not None else 1
        event = build_task_failed_event(
            payload=payload,
            run=run,
            attempt=attempt,
            error_code=error_code,
            error_message=error_message,
            retryable=retryable,
            retries_exhausted=retries_exhausted,
        )

        await self._publish_to_results(event=event, correlation_id=payload.get("correlationId"))

        logger.warning(
            "task_failed_published",
            job_id=event["jobId"],
            task_id=event["taskId"],
            attempt=attempt,
            run=run,
            error_code=error_code,
            target_exchange=RESULTS_EXCHANGE,
        )
        return event

    async def _publish_to_results(
        self,
        event: dict[str, Any],
        correlation_id: str | None,
    ) -> None:
        """Publish a persistent JSON event to the `campaign.results` fanout exchange."""
        amqp_message = aio_pika.Message(
            body=json.dumps(event).encode("utf-8"),
            content_type="application/json",
            delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
            correlation_id=correlation_id,
            message_id=event["messageId"],
        )

        if self._results_exchange is not None:
            await self._results_exchange.publish(
                amqp_message,
                routing_key="",
                mandatory=True,
            )
            return

        assert self._channel is not None
        await self._channel.default_exchange.publish(
            amqp_message,
            routing_key=RESULTS_EXCHANGE,
            mandatory=True,
        )

    async def _on_message(self, message: AbstractIncomingMessage) -> None:
        """Handle a single incoming task message from `campaign.analysis`."""
        try:
            payload: dict[str, Any] = json.loads(message.body.decode("utf-8"))
            if not isinstance(payload, dict):
                raise ValueError("message body is not a JSON object")
        except (ValueError, RecursionError) as exc:
            logger.error("invalid_json_message", error=str(exc))
            await message.reject(requeue=False)
            return

        attempt = self._extract_attempt(payload, message)
        run_id = self._extract_run(payload)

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

            company_id = payload.get("companyId")
            task_input = payload.get("input")
            brief_file_id = task_input.get("briefFileId") if isinstance(task_input, dict) else None

            if not isinstance(company_id, str) or not company_id.strip():
                raise NonRetryableTaskError(
                    code="INVALID_MESSAGE",
                    message="Task message is missing required companyId.",
                )
            if not isinstance(brief_file_id, str) or not brief_file_id.strip():
                raise NonRetryableTaskError(
                    code="INVALID_MESSAGE",
                    message="Task message is missing required input.briefFileId.",
                )

            # Decision D6: read-only fetch of the brief from File Service
            brief_content = await self._file_service_client.fetch_brief_content(
                brief_file_id=brief_file_id,
                company_id=company_id,
                job_id=payload.get("jobId"),
                task_id=payload.get("taskId"),
            )

            # Call the LLM API through the circuit breaker
            analysis_result = await self._process_brief(
                payload=payload,
                brief_content=brief_content,
            )

            # Publish `campaign.task.succeeded` with structured `output.summary`
            await self.publish_task_succeeded(
                payload=payload,
                attempt=attempt,
                run_id=run_id,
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
        brief_content: dict[str, Any],
    ) -> dict[str, Any]:
        """Analyze the campaign brief via the LLM client."""
        return await self._llm_client.analyze_brief(payload, brief_content=brief_content)

    @staticmethod
    def _classify_error(error: Exception) -> tuple[str, str, bool]:
        """Map an exception to `(error_code, user_safe_message, is_retryable)`."""
        if isinstance(error, NonRetryableTaskError):
            return error.code, error.message, False
        if isinstance(error, pybreaker.CircuitBreakerError):
            return "CIRCUIT_OPEN", "Analysis provider circuit breaker is open.", True
        if isinstance(error, httpx.TimeoutException):
            return "AI_PROVIDER_TIMEOUT", "Upstream service timed out while analyzing brief.", True
        if isinstance(error, httpx.HTTPStatusError):
            status = error.response.status_code
            if status == 429:
                return "AI_PROVIDER_RATE_LIMITED", "Analysis provider rate limit exceeded.", True
            if status >= 500:
                return "DEPENDENCY_UNAVAILABLE", "Upstream service returned a server error.", True
            return "INTERNAL_ERROR", "Upstream service rejected the analysis request.", False
        if isinstance(error, httpx.HTTPError):
            return "DEPENDENCY_UNAVAILABLE", "Upstream service is unreachable.", True
        return "INTERNAL_ERROR", "Unexpected error while analyzing campaign brief.", True

    async def _handle_failure(
        self,
        message: AbstractIncomingMessage,
        payload: dict[str, Any],
        attempt: int,
        run_id: int | None,
        error: Exception,
    ) -> None:
        """Route retryable failures to `campaign.retry` or publish terminal `campaign.task.failed`."""
        error_code, safe_message, is_retryable = self._classify_error(error)
        retry_delay = get_retry_delay_for_attempt(attempt) if is_retryable else None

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

        # Terminal failure (non-retryable error or retries exhausted)
        retries_exhausted = is_retryable and (retry_delay is None)
        try:
            await self.publish_task_failed(
                payload=payload,
                attempt=attempt,
                run_id=run_id,
                error_code=error_code,
                error_message=safe_message,
                retryable=is_retryable,
                retries_exhausted=retries_exhausted,
            )
        except Exception as publish_exc:
            logger.exception("task_failed_event_publish_error", error=str(publish_exc))

        await message.nack(requeue=False)
        logger.error(
            "task_terminal_failure_sent_to_dlq",
            job_id=payload.get("jobId"),
            task_id=payload.get("taskId"),
            attempt=attempt,
            run=run_id,
            error_code=error_code,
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
        except (TypeError, ValueError, OverflowError):
            return 1

    @staticmethod
    def _extract_run(payload: dict[str, Any]) -> int:
        """Extract 1-based run number from payload (defaults to 1)."""
        raw_run = payload.get("run")
        try:
            run = int(raw_run) if raw_run is not None else 1
            return max(1, run)
        except (TypeError, ValueError, OverflowError):
            return 1
