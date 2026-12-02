"""
Async HTTP client for storing full brief analysis results in the File Service (IFiles).

Uploads the structured analysis JSON payload to `/api/v1/files` and returns the
generated `fileId` (used as `analysisFileId` in downstream tasks).
"""

from __future__ import annotations

import json
from datetime import datetime, timezone
from typing import Any

import httpx
import structlog

logger = structlog.get_logger(__name__)


class FileServiceClient:
    """Async HTTP client for persisting JSON analysis artifacts to the File Service."""

    def __init__(
        self,
        base_url: str,
        endpoint: str = "/api/v1/files",
        timeout_seconds: float = 30.0,
        upload_format: str = "multipart",
        transport: httpx.AsyncBaseTransport | None = None,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.endpoint = endpoint
        self.timeout_seconds = timeout_seconds
        self.upload_format = upload_format.lower()

        self._client = httpx.AsyncClient(
            base_url=self.base_url,
            timeout=httpx.Timeout(timeout_seconds),
            transport=transport,
        )

    async def store_analysis(
        self,
        payload: dict[str, Any],
        analysis_result: dict[str, Any],
    ) -> str:
        """Format the full LLM analysis as JSON, POST it to the File Service, and return `fileId`."""
        job_id = payload.get("jobId", "unknown_job")
        task_id = payload.get("taskId", "unknown_task")
        filename = f"analysis_{job_id}_{task_id}.json"

        document: dict[str, Any] = {
            "jobId": job_id,
            "taskId": task_id,
            "taskType": "BRIEF_ANALYSIS",
            "correlationId": payload.get("correlationId"),
            "generatedAt": datetime.now(timezone.utc).isoformat(),
            "analysis": analysis_result,
        }
        if payload.get("run") is not None:
            document["run"] = payload["run"]

        log = logger.bind(
            job_id=job_id,
            task_id=task_id,
            endpoint=self.endpoint,
            filename=filename,
            upload_format=self.upload_format,
        )
        log.info("file_service_upload_started")

        try:
            if self.upload_format == "json":
                response = await self._client.post(
                    self.endpoint,
                    json={
                        "filename": filename,
                        "contentType": "application/json",
                        "content": document,
                    },
                )
            else:
                json_bytes = json.dumps(document, ensure_ascii=False).encode("utf-8")
                response = await self._client.post(
                    self.endpoint,
                    files={"file": (filename, json_bytes, "application/json")},
                    data={"jobId": str(job_id), "taskId": str(task_id)},
                )

            response.raise_for_status()
            body = response.json()
        except httpx.TimeoutException as exc:
            log.error(
                "file_service_upload_timeout",
                timeout_seconds=self.timeout_seconds,
                error=str(exc),
            )
            raise
        except httpx.HTTPError as exc:
            log.error("file_service_upload_failed", error=str(exc))
            raise

        file_id = self._extract_file_id(body)
        log.info("file_service_upload_succeeded", analysis_file_id=file_id)
        return file_id

    @staticmethod
    def _extract_file_id(response_body: Any) -> str:
        """Extract `fileId` from the File Service JSON response."""
        if not isinstance(response_body, dict):
            raise ValueError("File Service response must be a JSON object")

        file_id = (
            response_body.get("fileId")
            or response_body.get("file_id")
            or response_body.get("id")
        )
        if not file_id or not isinstance(file_id, str):
            raise ValueError(
                f"File Service response missing valid 'fileId': {response_body}"
            )
        return file_id

    async def close(self) -> None:
        """Close the underlying async HTTP client."""
        await self._client.aclose()