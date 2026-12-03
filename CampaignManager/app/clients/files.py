"""Client of the File Service internal API (file-service/docs/openapi.yaml).

Internal routes take no user JWT (accepted risk D12): companyId always comes from our own
token check and is sent in the query string or the body.
"""

import hashlib
from dataclasses import dataclass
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


class FileServiceError(AppError):
    """The File Service refused a request we built: a bug on one side, never the user's fault."""


@dataclass(frozen=True)
class StoredFile:
    file_id: str
    content_type: str
    size_bytes: int
    sha256: str


@dataclass(frozen=True)
class DownloadLink:
    url: str
    expires_at: str


class FilesClient:
    def __init__(
        self,
        base_url: str,
        connect_timeout_s: float,
        read_timeout_s: float,
        upload_read_timeout_s: float,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self._upload_timeout = httpx.Timeout(upload_read_timeout_s, connect=connect_timeout_s)
        self._http = httpx.AsyncClient(
            base_url=base_url,
            timeout=httpx.Timeout(read_timeout_s, connect=connect_timeout_s),
            transport=transport,
        )

    async def aclose(self) -> None:
        await self._http.aclose()

    async def store_brief(
        self, *, company_id: str, campaign_id: str, filename: str, content_type: str, data: bytes
    ) -> StoredFile:
        """Upload the validated brief as the raw body (not multipart), with its canonical type."""
        params = {
            "companyId": company_id,
            "kind": "brief",
            "campaignId": campaign_id,
            "filename": filename,
        }
        headers = {
            "Content-Type": content_type,
            "X-Content-SHA256": hashlib.sha256(data).hexdigest(),
        }
        body = await self._send(
            "POST",
            "/internal/v1/files",
            params=params,
            content=data,
            headers=headers,
            http_timeout=self._upload_timeout,
        )
        if body.get("companyId") != company_id:
            raise FileServiceError("File service returned a file of another company.")
        return StoredFile(
            file_id=body["fileId"],
            content_type=body["contentType"],
            size_bytes=body["sizeBytes"],
            sha256=body["sha256"],
        )

    async def create_download_link(
        self, *, file_id: str, company_id: str, user_id: str
    ) -> DownloadLink:
        """Personal 15-minute link (FR12). The url is relative and returned unchanged."""
        body = await self._send(
            "POST",
            f"/internal/v1/files/{file_id}/download-links",
            json={"companyId": company_id, "userId": user_id},
        )
        return DownloadLink(url=body["url"], expires_at=body["expiresAt"])

    async def delete_task_files(self, *, company_id: str, task_id: str, run: int) -> int:
        """Compensation: delete the files of one run of a task. Idempotent, safe to retry."""
        body = await self._send(
            "DELETE",
            "/internal/v1/files",
            params={"companyId": company_id, "taskId": task_id, "run": run},
        )
        return body["deleted"]

    async def _send(
        self,
        method: str,
        path: str,
        *,
        headers: dict[str, str] | None = None,
        http_timeout: Any = httpx.USE_CLIENT_DEFAULT,
        **kwargs: Any,
    ) -> dict:
        headers = dict(headers or {})
        correlation_id = structlog.contextvars.get_contextvars().get("correlation_id")
        if correlation_id:
            headers[CORRELATION_HEADER] = correlation_id
        try:
            response = await self._http.request(
                method, path, headers=headers, timeout=http_timeout, **kwargs
            )
        except httpx.TransportError as exc:  # timeouts included
            log.warning("file_service_unreachable", error=type(exc).__name__)
            raise ServiceUnavailableError(
                "File service unavailable.", DEFAULT_RETRY_AFTER_S
            ) from exc
        if response.is_success:
            return response.json()
        raise _map_error(response)


def _map_error(response: httpx.Response) -> AppError:
    status = response.status_code
    log.warning("file_service_error", status=status, code=_error_code(response))
    if status == 409 or status >= 500:  # 409: same upload in progress elsewhere, retry later
        return ServiceUnavailableError("File service unavailable.", _retry_after(response))
    if status == 404:
        return NotFoundError("File not found.")
    if status == 413:
        return FileTooLargeError("The file is too large.")
    if status == 415:
        return UnsupportedFileTypeError("The file type is not supported.")
    return FileServiceError("File service rejected the request.")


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
