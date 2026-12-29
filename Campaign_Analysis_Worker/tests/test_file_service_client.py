import asyncio

import httpx
import pytest

from src.errors import NonRetryableTaskError
from src.file_service_client import FileServiceClient
from tests.documents import DOCX_TYPE, SENTENCE, docx, paragraph


def fetch(response: httpx.Response) -> dict:
    def handler(request: httpx.Request) -> httpx.Response:
        assert request.url.path == "/internal/v1/files/fil_1/content"
        assert request.url.params["companyId"] == "org_1"
        return response

    async def run() -> dict:
        client = FileServiceClient("http://files", transport=httpx.MockTransport(handler))
        try:
            return await client.fetch_brief_content("fil_1", "org_1")
        finally:
            await client.close()

    return asyncio.run(run())


def test_docx_is_returned_as_text():
    response = httpx.Response(
        200, content=docx(paragraph(SENTENCE)), headers={"content-type": DOCX_TYPE}
    )
    assert fetch(response) == {
        "briefFileId": "fil_1",
        "contentType": DOCX_TYPE,
        "content": SENTENCE,
    }


@pytest.mark.parametrize(("status", "code"), [(404, "INPUT_NOT_FOUND"), (403, "TENANT_MISMATCH")])
def test_refused(status, code):
    with pytest.raises(NonRetryableTaskError) as caught:
        fetch(httpx.Response(status))
    assert caught.value.code == code


def test_server_error_is_left_for_retry():
    with pytest.raises(httpx.HTTPStatusError):
        fetch(httpx.Response(500))
