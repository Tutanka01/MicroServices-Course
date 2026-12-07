import asyncio
import json

import httpx
import pytest
import structlog
from fastapi.testclient import TestClient

from app.clients.auth import AuthClient
from app.clients.base import InternalServiceError
from app.clients.files import DownloadLink, FilesClient, FileServiceError, StoredFile
from app.clients.guidelines import GuidelinesClient
from app.core.errors import (
    FileTooLargeError,
    NotFoundError,
    ServiceUnavailableError,
    UnsupportedFileTypeError,
)
from app.main import create_app

BASE = "http://file-service:8080"
STORED = {
    "fileId": "file_k3j5mfrggzdfmztwq2lknnwg23",
    "companyId": "co_1",
    "kind": "brief",
    "contentType": "application/pdf",
    "sizeBytes": 9,
    "sha256": "abc",
    "createdAt": "2026-12-03T10:00:00Z",
}


def _call(handler, action):
    async def main():
        client = FilesClient(BASE, 2.0, 5.0, 20.0, transport=httpx.MockTransport(handler))
        try:
            return await action(client)
        finally:
            await client.aclose()

    return asyncio.run(main())


def _store(client: FilesClient):
    return client.store_brief(
        company_id="co_1",
        campaign_id="cmp_1",
        filename="brief.pdf",
        content_type="application/pdf",
        data=b"%PDF-1.7\n",
    )


def test_store_brief_sends_raw_body_with_metadata_in_query() -> None:
    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["request"] = request
        return httpx.Response(201, json=STORED)

    async def action(client):
        with structlog.contextvars.bound_contextvars(correlation_id="cid-1"):
            return await _store(client)

    result = _call(handler, action)
    request = seen["request"]

    assert result == StoredFile("file_k3j5mfrggzdfmztwq2lknnwg23", "application/pdf", 9, "abc")
    assert request.method == "POST"
    assert request.url.path == "/internal/v1/files"
    assert dict(request.url.params) == {
        "companyId": "co_1",
        "kind": "brief",
        "campaignId": "cmp_1",
        "filename": "brief.pdf",
    }
    assert request.content == b"%PDF-1.7\n"
    assert request.headers["Content-Type"] == "application/pdf"
    assert len(request.headers["X-Content-SHA256"]) == 64
    assert request.headers["X-Correlation-ID"] == "cid-1"
    assert request.extensions["timeout"]["read"] == 20.0  # upload timeout, Table 13


def test_store_brief_rejects_a_file_of_another_company() -> None:
    def handler(request):
        return httpx.Response(201, json={**STORED, "companyId": "co_other"})

    with pytest.raises(FileServiceError):
        _call(handler, _store)


def test_503_keeps_the_retry_after_of_the_file_service() -> None:
    def handler(request):
        return httpx.Response(503, headers={"Retry-After": "7"})

    with pytest.raises(ServiceUnavailableError) as caught:
        _call(handler, _store)
    assert caught.value.headers == {"Retry-After": "7"}


def test_unreachable_file_service_is_a_503() -> None:
    def handler(request):
        raise httpx.ConnectTimeout("timed out", request=request)

    with pytest.raises(ServiceUnavailableError):
        _call(handler, _store)


@pytest.mark.parametrize(
    ("status", "error"),
    [
        (404, NotFoundError),
        (409, ServiceUnavailableError),
        (413, FileTooLargeError),
        (415, UnsupportedFileTypeError),
        (400, InternalServiceError),
        (500, ServiceUnavailableError),
    ],
)
def test_error_statuses_are_mapped(status: int, error: type) -> None:
    def handler(request):
        return httpx.Response(status, json={"error": {"code": "X", "message": "m"}})

    with pytest.raises(error):
        _call(handler, _store)


def test_create_download_link_sends_company_and_user() -> None:
    seen = {}

    def handler(request):
        seen["request"] = request
        url = "/api/v1/files/file_x/download?token=t"
        return httpx.Response(201, json={"url": url, "expiresAt": "2026-12-03T10:15:00Z"})

    async def action(client):
        return await client.create_download_link(file_id="file_x", company_id="co_1", user_id="u_1")

    result = _call(handler, action)

    assert seen["request"].url.path == "/internal/v1/files/file_x/download-links"
    assert json.loads(seen["request"].content) == {"companyId": "co_1", "userId": "u_1"}
    assert result == DownloadLink("/api/v1/files/file_x/download?token=t", "2026-12-03T10:15:00Z")


def test_delete_task_files_always_sends_the_run() -> None:
    seen = {}

    def handler(request):
        seen["request"] = request
        return httpx.Response(200, json={"deleted": 2})

    async def action(client):
        return await client.delete_task_files(company_id="co_1", task_id="task_1", run=3)

    assert _call(handler, action) == 2
    assert seen["request"].method == "DELETE"
    assert dict(seen["request"].url.params) == {
        "companyId": "co_1",
        "taskId": "task_1",
        "run": "3",
    }


def test_app_opens_the_internal_clients() -> None:
    app = create_app()
    with TestClient(app):
        assert isinstance(app.state.files_client, FilesClient)
        assert isinstance(app.state.auth_client, AuthClient)
        assert isinstance(app.state.guidelines_client, GuidelinesClient)
