"""
Read-only async HTTP client for fetching brief content from the File Service (Decision D6).

Reads the brief via `GET /internal/v1/files/{briefFileId}/content?companyId={companyId}`.
Nothing is written back to the File Service by the Campaign Analysis Worker.
"""

from __future__ import annotations

from typing import Any

import httpx
import structlog

logger = structlog.get_logger(__name__)


class NonRetryableTaskError(Exception):
    """Domain or validation error that should fail immediately without retrying."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


class FileServiceClient:
    """Read-only async HTTP client for retrieving brief files from the File Service."""

    def __init__(
        self,
        base_url: str,
        timeout_seconds: float = 30.0,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.timeout_seconds = timeout_seconds

        self._client = httpx.AsyncClient(
            base_url=self.base_url,
            timeout=httpx.Timeout(timeout_seconds),
            transport=transport,
        )

    async def fetch_brief_content(
        self,
        brief_file_id: str,
        company_id: str,
        job_id: str | None = None,
        task_id: str | None = None,
    ) -> dict[str, Any]:
        """Download raw brief content via GET /internal/v1/files/{id}/content?companyId=..."""
        endpoint = f"/internal/v1/files/{brief_file_id}/content"
        log = logger.bind(
            job_id=job_id,
            task_id=task_id,
            company_id=company_id,
            brief_file_id=brief_file_id,
            endpoint=endpoint,
        )
        log.info("file_service_brief_fetch_started")

        try:
            response = await self._client.get(
                endpoint,
                params={"companyId": company_id},
            )
            if response.status_code == 404:
                raise NonRetryableTaskError(
                    code="INPUT_NOT_FOUND",
                    message="Brief file was not found in the File Service.",
                )
            if response.status_code in (400, 403):
                raise NonRetryableTaskError(
                    code="TENANT_MISMATCH",
                    message="Brief file access denied or invalid tenant parameters.",
                )
            response.raise_for_status()
        except NonRetryableTaskError:
            log.warning("file_service_brief_not_accessible")
            raise
        except httpx.TimeoutException as exc:
            log.error(
                "file_service_brief_fetch_timeout",
                timeout_seconds=self.timeout_seconds,
                error=str(exc),
            )
            raise
        except httpx.HTTPError as exc:
            log.error("file_service_brief_fetch_failed", error=str(exc))
            raise

        content_type = response.headers.get("content-type", "text/plain")
        text_content = response.content.decode("utf-8", errors="replace")

        log.info(
            "file_service_brief_fetch_succeeded",
            content_type=content_type,
            size_bytes=len(response.content),
        )
        return {
            "briefFileId": brief_file_id,
            "contentType": content_type,
            "content": text_content,
        }

    async def close(self) -> None:
        """Close the underlying async HTTP client."""
        await self._client.aclose()
