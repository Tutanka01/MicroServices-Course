import hashlib
import requests

from src.config import settings


ALLOWED_CONTENT_TYPES = {"image/png"}


class FileServiceError(RuntimeError):
    def __init__(self, message, retryable=True, status_code=None):
        super().__init__(message)
        self.retryable = retryable
        self.status_code = status_code


class FileServiceClient:

    def __init__(self, session=None):
        self.session = session or requests.Session()

    def upload(
        self,
        *,
        content: bytes,
        content_type: str,
        task_id: str,
        campaign_id: str,
        company_id: str,
        run: str,
    ) -> dict:
        if content_type not in ALLOWED_CONTENT_TYPES:
            raise FileServiceError(
                f"Unsupported content type: {content_type}",
                False,
            )

        if len(content) > settings.max_file_size:
            raise FileServiceError(
                "Generated file exceeds 100 MiB limit",
                False,
            )

        digest = hashlib.sha256(content).hexdigest()
        url = settings.file_service_base_url + settings.file_service_upload_path

        headers = {
            "Content-Type": content_type,
            "Content-Length": str(len(content)),
            "X-Content-SHA256": digest,
            "Accept": "application/json",
        }

        if settings.file_service_token:
            headers["Authorization"] = f"Bearer {settings.file_service_token}"

        params = {
            "companyId": company_id,
            "kind": "asset",
            "campaignId": campaign_id,
            "taskId": task_id,
            "run": run,
        }

        try:
            response = self.session.post(
                url,
                params=params,
                data=content,
                headers=headers,
                timeout=(
                    min(5, settings.active_file_timeout),
                    settings.active_file_timeout,
                ),
            )
        except requests.RequestException as exc:
            raise FileServiceError(
                f"File Service request failed: {exc}",
                True,
            ) from exc

        # 409: the same (taskId, run) upload is still in progress.
        if response.status_code >= 500 or response.status_code in (408, 409, 429):
            raise FileServiceError(
                f"Temporary File Service error {response.status_code}",
                True,
                response.status_code,
            )

        if response.status_code not in (200, 201):
            raise FileServiceError(
                f"File Service rejected upload ({response.status_code}): "
                f"{response.text[:400]}",
                False,
                response.status_code,
            )

        try:
            data = response.json()
        except ValueError as exc:
            raise FileServiceError(
                "File Service returned invalid JSON",
                True,
                response.status_code,
            ) from exc

        file_id = data.get("fileId") or data.get("id")
        content_type_out = data.get("contentType")
        size = data.get("sizeBytes")

        if not file_id or content_type_out != content_type or size is None:
            raise FileServiceError(
                "Response must contain fileId, contentType and sizeBytes",
                False,
                response.status_code,
            )

        try:
            size = int(size)
        except (TypeError, ValueError) as exc:
            raise FileServiceError(
                "Invalid sizeBytes in File Service response",
                False,
            ) from exc

        if size != len(content):
            raise FileServiceError(
                "File Service sizeBytes differs from uploaded content",
                False,
            )

        return {
            "fileId": str(file_id),
            "contentType": content_type_out,
            "sizeBytes": size,
        }
