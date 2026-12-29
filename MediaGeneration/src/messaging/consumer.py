"""RabbitMQ consumer for image-generation tasks."""
from __future__ import annotations
import json
import logging
import signal
import socket
import sys
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any
import pika

from src.config import settings
from src.messaging.publisher import RabbitPublisher
from src.models.messages import (
    build_failure_result, build_started_event,
    build_success_result, validate_media_task,
)
from src.services.file_service import FileServiceClient, FileServiceError
from src.services.media_provider import get_provider

log = logging.getLogger(__name__)

# Initial attempt is 1. Failures on attempts 1/2/3 schedule 2/3/4.
RETRY_DELAY_BY_ATTEMPT = {1: "10s", 2: "60s", 3: "300s"}

HEARTBEAT_SECONDS = 5

# Shown to the user through campaign.task.failed: never put exception text here.
ERROR_MESSAGES = {
    "PROVIDER_TIMEOUT": "Image generation took too long.",
    "MEDIA_TASK_FAILED": "The image could not be generated or saved.",
}

class JsonFormatter(logging.Formatter):
    """One JSON line per log record, like the other services."""

    def format(self, record):
        line = {
            "timestamp": datetime.fromtimestamp(record.created, timezone.utc).isoformat(timespec="milliseconds"),
            "service": "media-worker",
            "replica": socket.gethostname(),
            "level": record.levelname,
            "event": record.getMessage(),
        }
        for key in ("taskId", "jobId", "correlationId"):
            if hasattr(record, key):
                line[key] = getattr(record, key)
        if record.exc_info:
            line["exception"] = self.formatException(record.exc_info)
        return json.dumps(line, default=str)

def touch_heartbeat(connection):
    """Refresh the file the Docker HEALTHCHECK reads, then schedule the next refresh."""
    Path(settings.heartbeat_file).touch()
    connection.call_later(HEARTBEAT_SECONDS, lambda: touch_heartbeat(connection))

class MediaWorker:
    def __init__(self, channel, provider=None, file_client=None, publisher=None):
        self.channel = channel
        self.publisher = publisher or RabbitPublisher(channel)
        self.provider = provider or get_provider()
        self.file_client = file_client or FileServiceClient()

    def process(self, task, payload: dict[str, Any]):
        self.publisher.publish_event(build_started_event(task))
        started = time.monotonic()
        generated = self.provider.generate(payload, timeout_seconds=settings.active_provider_timeout)
        if time.monotonic() - started > settings.image_watchdog_seconds:
            raise TimeoutError(f"Image attempt exceeded {settings.image_watchdog_seconds}s during generation")
        if generated.content_type != "image/png":
            raise ValueError("Provider must return image/png")
        if not generated.content:
            raise ValueError("Provider returned an empty image")
        file_info = self.file_client.upload(
            content=generated.content,
            content_type=generated.content_type,
            task_id=task.task_id,
            campaign_id=task.campaign_id,
            company_id=task.company_id,
            run=task.run,)
        elapsed = time.monotonic() - started
        if elapsed > settings.image_watchdog_seconds:
            raise TimeoutError(f"Image attempt exceeded {settings.image_watchdog_seconds}s including File Service upload")
        return build_success_result(task, file_info), elapsed

    @staticmethod
    def _is_retryable(exc: Exception) -> bool:
        # AMQPError: the broker refused or lost a publish (started or succeeded event).
        if isinstance(exc, (TimeoutError, pika.exceptions.AMQPError)):
            return True
        if isinstance(exc, FileServiceError):
            return exc.retryable
        # Unknown/programming errors are terminal until a provider-specific
        # transient exception class is explicitly added.
        return False

    def on_message(self, ch, method, properties, body):
        try:
            payload = json.loads(body.decode("utf-8"))
            task = validate_media_task(payload)
        # ValueError covers validation, encoding and JSON errors, and oversized integers.
        except (ValueError, RecursionError) as exc:
            log.warning("Invalid media task; dead-lettering: %s", exc)
            ch.basic_nack(delivery_tag=method.delivery_tag, requeue=False)
            return

        ids = {"taskId": task.task_id, "jobId": task.raw["jobId"], "correlationId": task.raw["correlationId"]}
        try:
            result, elapsed = self.process(task, payload)
            self.publisher.publish_event(result)
            log.info("Media task succeeded: run=%s attempt=%s elapsed=%.3fs",
                     task.run, task.attempt, elapsed, extra=ids)
            ch.basic_ack(delivery_tag=method.delivery_tag)
            return
        except Exception as exc:
            log.exception("Media attempt %s failed", task.attempt, extra=ids)
            retryable = self._is_retryable(exc)
            delay = RETRY_DELAY_BY_ATTEMPT.get(task.attempt) if retryable else None

            # Intermediate failure: schedule retry only; publish NO failed event.
            if delay is not None and task.attempt < settings.max_attempt:
                retry_payload = dict(payload)
                retry_payload["attempt"] = task.attempt + 1
                try:
                    self.publisher.publish_retry(retry_payload, delay)
                except Exception:
                    log.exception("Retry publication failed; requeueing original delivery", extra=ids)
                    ch.basic_nack(delivery_tag=method.delivery_tag, requeue=True)
                    return
                ch.basic_ack(delivery_tag=method.delivery_tag)
                return

            # Permanent failure or retry exhaustion: terminal failed event.
            retries_exhausted = retryable and task.attempt >= settings.max_attempt
            code = "PROVIDER_TIMEOUT" if isinstance(exc, TimeoutError) else "MEDIA_TASK_FAILED"
            failure = build_failure_result(task, code, ERROR_MESSAGES[code], retryable, retries_exhausted)
            try:
                self.publisher.publish_event(failure)
            except Exception:
                log.exception("Could not publish terminal failure; requeueing original", extra=ids)
                ch.basic_nack(delivery_tag=method.delivery_tag, requeue=True)
                return
            ch.basic_ack(delivery_tag=method.delivery_tag)

def run():
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(JsonFormatter())
    logging.basicConfig(level=logging.INFO, handlers=[handler])
    connection = pika.BlockingConnection(pika.URLParameters(settings.rabbitmq_url))
    channel = connection.channel()
    channel.confirm_delivery()
    # The message broker owns the topology: the worker only verifies its input queue.
    channel.queue_declare(queue=settings.task_queue, passive=True)
    worker = MediaWorker(channel)
    channel.basic_qos(prefetch_count=1)
    channel.basic_consume(queue=settings.task_queue, on_message_callback=worker.on_message, auto_ack=False)
    # docker stop: finish the current task, then leave start_consuming.
    signal.signal(signal.SIGTERM, lambda *_: connection.add_callback_threadsafe(channel.stop_consuming))
    touch_heartbeat(connection)
    log.info("Consuming %s; results=%s; retries=%s",
             settings.task_queue, settings.results_exchange, settings.retry_exchange)
    try:
        channel.start_consuming()
    finally:
        if connection.is_open:
            connection.close()
