"""Client of the File Service internal API (file-service/docs/openapi.yaml)."""

import hashlib
from dataclasses import dataclass

import httpx

from app.clients.base import InternalServiceError, ServiceClient


class FileServiceError(InternalServiceError):
    """The File Service answered something we cannot trust (e.g. another company's file)."""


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


class FilesClient(ServiceClient):
    service_name = "File service"

    def __init__(
        self,
        base_url: str,
        connect_timeout_s: float,
        read_timeout_s: float,
        upload_read_timeout_s: float,
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        super().__init__(base_url, connect_timeout_s, read_timeout_s, transport)
        self._upload_timeout = httpx.Timeout(upload_read_timeout_s, connect=connect_timeout_s)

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
