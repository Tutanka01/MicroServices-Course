"""Entry point for the Campaign Analysis Worker service."""

import asyncio
import logging
import os
import signal

import structlog

from src.consumer import AnalysisConsumer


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

    consumer = AnalysisConsumer(rabbitmq_url=rabbitmq_url)
    stop_event = asyncio.Event()

    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        try:
            loop.add_signal_handler(sig, stop_event.set)
        except NotImplementedError:
            pass

    logger.info("worker_starting")
    await consumer.start()

    try:
        await stop_event.wait()
    finally:
        logger.info("worker_shutting_down")
        await consumer.close()


def main() -> None:
    """Run the async worker event loop."""
    asyncio.run(run())


if __name__ == "__main__":
    main()