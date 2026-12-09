"""Logs (one JSON line per event) and Prometheus metrics (architecture document, section 4.5).

Never log passwords, tokens, emails or request bodies: only ids, routes, status codes and times.
"""

import json
import logging
import os
import re
import socket
import sys
import time
import uuid
from contextvars import ContextVar
from datetime import datetime, timezone

from fastapi import FastAPI, Request
from prometheus_client import Counter, Histogram

SERVICE_NAME = "auth-company"
# Same rule as the File Service: letters, digits and . _ : - only, at most 128 characters
CORRELATION_ID_PATTERN = re.compile(r"^[A-Za-z0-9._:-]{1,128}$")
# Health checks run every 10 s: their logs are hidden unless LOG_LEVEL=DEBUG
QUIET_ROUTES = {"/health/live", "/health/ready", "/metrics"}

# The correlation id of the request being handled, so every log line can include it
correlation_id_var: ContextVar[str] = ContextVar("correlation_id", default="-")

REQUESTS = Counter("auth_http_requests_total", "HTTP requests answered", ["method", "route", "status"])
DURATION = Histogram("auth_http_request_duration_seconds", "Time to answer an HTTP request", ["method", "route"])
LOGINS = Counter("auth_logins_total", "Login attempts", ["result"])
REGISTRATIONS = Counter("auth_registrations_total", "New companies registered")
PROFILE_VERSIONS = Counter("auth_brand_profile_versions_total", "New brand profile versions saved")

logger = logging.getLogger(SERVICE_NAME)


class JsonFormatter(logging.Formatter):
    """Turn a log record into one JSON line that Docker and log tools can read."""

    def format(self, record: logging.LogRecord) -> str:
        line = {
            "timestamp": datetime.fromtimestamp(record.created, timezone.utc).isoformat(timespec="milliseconds"),
            "service": SERVICE_NAME,
            "replica": socket.gethostname(),
            "level": record.levelname,
            "correlationId": correlation_id_var.get(),
            "event": record.getMessage(),
        }
        line.update(getattr(record, "fields", {}))
        if record.exc_info:
            line["errorType"] = record.exc_info[0].__name__  # only the type: no stack trace, no secrets
        return json.dumps(line)


class StdoutHandler(logging.Handler):
    """Write each log line to the standard output (Docker collects it from there)."""

    def emit(self, record: logging.LogRecord) -> None:
        sys.stdout.write(self.format(record) + "\n")
        sys.stdout.flush()


def setup_logging() -> None:
    """Send our logs to the standard output, as JSON lines."""
    handler = StdoutHandler()
    handler.setFormatter(JsonFormatter())
    logger.handlers = [handler]
    logger.setLevel(os.getenv("LOG_LEVEL", "INFO").upper())
    logger.propagate = False


def log_event(event: str, level: int = logging.INFO, **fields) -> None:
    """Write one log line, for example: log_event("login_succeeded", userId=...)."""
    logger.log(level, event, extra={"fields": fields})


def correlation_id_from(request: Request) -> str:
    """The caller's X-Correlation-ID when it is safe, otherwise a new id (no log injection)."""
    value = request.headers.get("X-Correlation-ID", "")
    return value if CORRELATION_ID_PATTERN.match(value) else str(uuid.uuid4())


def add_observability(app: FastAPI) -> None:
    """For every request: set the correlation id, count it, time it and write one log line."""

    @app.middleware("http")
    async def observe(request: Request, call_next):
        correlation_id = correlation_id_from(request)
        request.state.correlation_id = correlation_id
        context_token = correlation_id_var.set(correlation_id)
        start = time.perf_counter()
        status = 500
        try:
            response = await call_next(request)
            status = response.status_code
            response.headers["X-Correlation-ID"] = correlation_id
            return response
        finally:
            seconds = time.perf_counter() - start
            # The route template ("/internal/v1/companies/{companyId}/profile"), never the real ids:
            # one metric per route, not one per company
            route = request.scope["route"].path if "route" in request.scope else "unmatched"
            REQUESTS.labels(request.method, route, str(status)).inc()
            DURATION.labels(request.method, route).observe(seconds)
            level = logging.DEBUG if route in QUIET_ROUTES else logging.INFO
            log_event(
                "http_request", level, method=request.method, route=route, status=status,
                durationMs=round(seconds * 1000, 1),
            )
            correlation_id_var.reset(context_token)
