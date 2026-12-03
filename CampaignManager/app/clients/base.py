"""Shared HTTP plumbing for the internal service clients (SAD Table 13 timeouts).

Internal routes take no user JWT (accepted risk D12): companyId always comes from our own
token check. Every call forwards X-Correlation-ID.
"""

from typing import Any

import httpx
import structlog

from app.core.correlation import HEADER as CORRELATION_HEADER
from app.core.errors import (
    AppError,
    FileTooLargeError,
    NotFoundError,
    ServiceUnavailableError,
    UnsupportedFileTypeError,
)

log = structlog.get_logger()

DEFAULT_RETRY_AFTER_S = 5


class InternalServiceError(AppError):
    """Another service refused a request we built: a bug on one side, never the user's fault."""


class ServiceClient:
    service_name = "Internal service"

    def __init__(
        self,
        base_url: str,
        connect_timeout_s: float,
        read_timeout_s: float,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self._http = httpx.AsyncClient(
            base_url=base_url,
            timeout=httpx.Timeout(read_timeout_s, connect=connect_timeout_s),
            transport=transport,
        )

    async def aclose(self) -> None:
        await self._http.aclose()

    async def _send(
        self,
        method: str,
        path: str,
        *,
        headers: dict[str, str] | None = None,
        http_timeout: Any = httpx.USE_CLIENT_DEFAULT,
        **kwargs: Any,
    ) -> Any:
        headers = dict(headers or {})
        correlation_id = structlog.contextvars.get_contextvars().get("correlation_id")
        if correlation_id:
            headers[CORRELATION_HEADER] = correlation_id
        try:
            response = await self._http.request(
                method, path, headers=headers, timeout=http_timeout, **kwargs
            )
        except httpx.TransportError as exc:  # timeouts included
            log.warning(
                "internal_service_unreachable", service=self.service_name, error=type(exc).__name__
            )
            raise ServiceUnavailableError(
                f"{self.service_name} unavailable.", DEFAULT_RETRY_AFTER_S
            ) from exc
        if response.is_success:
            return response.json()
        raise self._map_error(response)

    def _map_error(self, response: httpx.Response) -> AppError:
        status = response.status_code
        log.warning(
            "internal_service_error",
            service=self.service_name,
            status=status,
            code=_error_code(response),
        )
        if status == 409 or status >= 500:  # 409: same work in progress elsewhere, retry later
            return ServiceUnavailableError(
                f"{self.service_name} unavailable.", _retry_after(response)
            )
        if status == 404:
            return NotFoundError("Resource not found.")
        if status == 413:
            return FileTooLargeError("The file is too large.")
        if status == 415:
            return UnsupportedFileTypeError("The file type is not supported.")
        return InternalServiceError(f"{self.service_name} rejected the request.")


def _error_code(response: httpx.Response) -> str | None:
    try:
        return response.json()["error"]["code"]
    except (ValueError, KeyError, TypeError):
        return None


def _retry_after(response: httpx.Response) -> int:
    try:
        return max(1, int(response.headers.get("Retry-After", DEFAULT_RETRY_AFTER_S)))
    except ValueError:
        return DEFAULT_RETRY_AFTER_S
