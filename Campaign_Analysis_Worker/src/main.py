"""Entry point for the Campaign Analysis Worker service."""

from __future__ import annotations

import asyncio
import logging
import os
import signal

import structlog

from src.consumer import AnalysisConsumer
from src.file_service_client import FileServiceClient
from src.llm_client import LLMClient


def configure_logging() -> None:
    """Configure structlog for structured JSON output."""
    logging.basicConfig(level=logging.INFO, format="%(message)s")
    structlog.configure(
        processors=[
            structlog.processors.TimeStamper(fmt="iso", utc=True),
            structlog.processors.add_log_level,
            structlog.processors.StackInfoRenderer(),
            structlog.processors.format_exc_info,
            structlog.processors.JSONRenderer(),
        ],
        wrapper_class=structlog.make_filtering_bound_logger(logging.INFO),
        cache_logger_on_first_use=True,
    )


async def run() -> None:
    """Start the AMQP consumer and keep running until a termination signal is received."""
    configure_logging()
    logger = structlog.get_logger(__name__)

    rabbitmq_url = os.getenv(
        "RABBITMQ_URL",
        "amqp://analysis-worker:analysis-worker-pass@localhost:5672/",
    )
    llm_service_url = os.getenv("LLM_SERVICE_URL", "http://llm-api:8080")
    llm_endpoint = os.getenv("LLM_ANALYSIS_ENDPOINT", "/api/v1/analyze")
    llm_timeout_seconds = float(os.getenv("LLM_TIMEOUT_SECONDS", "180"))

    file_service_url = os.getenv("FILE_SERVICE_URL", "http://file-service:8080")
    file_service_endpoint = os.getenv("FILE_SERVICE_ENDPOINT", "/api/v1/files")
    file_service_timeout_seconds = float(os.getenv("FILE_SERVICE_TIMEOUT_SECONDS", "30"))
    file_service_upload_format = os.getenv("FILE_SERVICE_UPLOAD_FORMAT", "multipart")

    llm_client = LLMClient(
        base_url=llm_service_url,
        endpoint=llm_endpoint,
        timeout_seconds=llm_timeout_seconds,
    )
    file_service_client = FileServiceClient(
        base_url=file_service_url,
        endpoint=file_service_endpoint,
        timeout_seconds=file_service_timeout_seconds,
        upload_format=file_service_upload_format,
    )
    consumer = AnalysisConsumer(
        rabbitmq_url=rabbitmq_url,
        llm_client=llm_client,
        file_service_client=file_service_client,
    )
    stop_event = asyncio.Event()

    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        try:
            loop.add_signal_handler(sig, stop_event.set)
        except NotImplementedError:
            pass

    logger.info(
        "worker_starting",
        llm_service_url=llm_service_url,
        file_service_url=file_service_url,
    )
    await consumer.start()

    try:
        await stop_event.wait()
    finally:
        logger.info("worker_shutting_down")
        await consumer.close()
        await file_service_client.close()
        llm_client.close()


def main() -> None:
    """Run the async worker event loop."""
    asyncio.run(run())


if __name__ == "__main__":
    main()