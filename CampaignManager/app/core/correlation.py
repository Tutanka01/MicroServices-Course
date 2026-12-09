"""Correlation id middleware: read or create X-Correlation-ID, bind it to logs, echo it back."""

import re
import uuid

import structlog

HEADER = "X-Correlation-ID"
_HEADER_BYTES = HEADER.lower().encode()
_VALID = re.compile(r"[A-Za-z0-9_-]{1,64}")  # fullmatch rejects log injection and oversized values


class CorrelationIdMiddleware:
    def __init__(self, app):
        self.app = app

    async def __call__(self, scope, receive, send):
        if scope["type"] != "http":  # lifespan and websocket pass through
            await self.app(scope, receive, send)
            return

        incoming = dict(scope["headers"]).get(_HEADER_BYTES, b"").decode("latin-1")
        correlation_id = incoming if _VALID.fullmatch(incoming) else str(uuid.uuid4())
        # Also kept in scope state so error handlers outside this middleware can read it.
        scope.setdefault("state", {})["correlation_id"] = correlation_id

        async def send_with_header(message):
            if message["type"] == "http.response.start":
                message["headers"] = [
                    *message["headers"],
                    (_HEADER_BYTES, correlation_id.encode()),
                ]
            await send(message)

        with structlog.contextvars.bound_contextvars(correlation_id=correlation_id):
            await self.app(scope, receive, send_with_header)
