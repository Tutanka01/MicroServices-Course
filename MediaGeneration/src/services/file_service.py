import hashlib
import requests
from src.config.settings import settings

class FileServiceError(RuntimeError):
    pass

def upload_generated_file(
    content: bytes,
    content_type: str,
    extension: str,
    task_id: str,
    run: str | int,
) -> dict:
    if len(content) > settings.max_file_size_bytes:
        raise FileServiceError(
            f"Generated file is {len(content)} bytes; maximum is {settings.max_file_size_bytes} bytes."
        )

    digest = hashlib.sha256(content).hexdigest()
    headers = {
        "Content-Type": content_type,
        "Content-Length": str(len(content)),
        "X-Content-SHA256": digest,
        # Header names for taskId/run must be confirmed against the File Service OpenAPI.
        "X-Task-Id": str(task_id),
        "X-Task-Run": str(run),
    }
    if settings.file_service_token:
        headers["Authorization"] = f"Bearer {settings.file_service_token}"

    url = f"{settings.file_service_url}{settings.file_service_upload_path}"
    try:
        response = requests.post(
            url,
            params={"taskId": task_id, "run": run},
            headers=headers,
            data=content,  # Raw bytes; intentionally NOT multipart/form-data.
            timeout=settings.file_service_timeout_seconds,
        )
    except requests.RequestException as exc:
        raise FileServiceError(f"File Service request failed: {exc}") from exc

    if response.status_code not in (200, 201):
        raise FileServiceError(
            f"File Service returned HTTP {response.status_code}: {response.text[:500]}"
        )

    try:
        data = response.json()
    except ValueError as exc:
        raise FileServiceError("File Service response was not valid JSON.") from exc

    file_id = data.get("fileId") or data.get("id")
    returned_content_type = data.get("contentType")
    size_bytes = data.get("sizeBytes")
    if not file_id or not returned_content_type or size_bytes is None:
        raise FileServiceError(
            "File Service response must provide fileId (or id), contentType and sizeBytes. "
            "Adjust this adapter to the exact OpenAPI schema."
        )

    return {
        "fileId": file_id,
        "contentType": returned_content_type,
        "sizeBytes": int(size_bytes),
        "created": response.status_code == 201,
    }
