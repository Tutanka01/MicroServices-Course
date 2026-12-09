"""Structured JSON logging."""

import logging

import structlog

from app.config import Settings


def configure_logging(settings: Settings) -> None:
    """Emit one JSON object per log line with timestamp, level, service and correlation_id."""
    service = settings.service_name

    def add_service(_logger: object, _method: str, event_dict: dict) -> dict:
        event_dict["service"] = service
        return event_dict

    structlog.configure(
        processors=[
            structlog.contextvars.merge_contextvars,
            structlog.processors.add_log_level,
            structlog.processors.TimeStamper(fmt="iso", utc=True),
            add_service,
            structlog.processors.JSONRenderer(),
        ],
        wrapper_class=structlog.make_filtering_bound_logger(
            logging.getLevelName(settings.log_level.upper())
        ),
    )
