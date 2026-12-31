import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from app.clients.files import StoredFile
from app.config import Settings
from app.core.errors import ServiceUnavailableError
from app.main import create_app
from tests.utils.fakes import FakeBroker
from tests.utils.tokens import COMPANY_ID, generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
PDF = b"%PDF-1.7\n" + b"x" * 100
MAX_BYTES = 1024


class FakeFiles:
    """Stands in for FilesClient: records the calls, optionally fails."""

    def __init__(self, error: Exception | None = None) -> None:
        self.calls: list[dict] = []
        self.error = error

    async def store_brief(self, **kwargs) -> StoredFile:
        self.calls.append(kwargs)
        if self.error:
            raise self.error
        return StoredFile("file_abc", kwargs["content_type"], len(kwargs["data"]), "sha")

    async def aclose(self) -> None:
        pass


@pytest.fixture
def app() -> FastAPI:
    settings = Settings(
        jwt_public_key=PUBLIC,
        jwt_public_key_path=None,
        max_brief_size_bytes=MAX_BYTES,
        max_uploads_per_hour=2,
    )
    return create_app(settings)


def _auth(**overrides: object) -> dict:
    return {"Authorization": f"Bearer {make_token(PRIVATE, **overrides)}"}


def _start(
    client: TestClient, app: FastAPI, files: FakeFiles, broker: FakeBroker | None = None
) -> str:
    """Swap the File Service and the broker for fakes and create a campaign; return its id."""
    app.state.files_client = files
    app.state.broker = broker or FakeBroker()
    response = client.post(
        "/api/v1/campaigns", json={"name": "Launch", "channels": ["WEB"]}, headers=_auth()
    )
    return response.json()["campaignId"]


def _upload(
    client: TestClient, campaign_id: str, name="brief.pdf", data=PDF, ctype=None, headers=None
):
    files = {"file": (name, data, ctype or "application/octet-stream")}
    return client.post(
        f"/api/v1/campaigns/{campaign_id}/brief",
        files=files,
        headers={**_auth(), **(headers or {})},
    )


def _count(app: FastAPI, table: str) -> int:
    connection = sqlite3.connect(make_url(app.state.settings.database_url).database)
    try:
        return connection.execute(f"SELECT count(*) FROM {table}").fetchone()[0]
    finally:  # Windows keeps the file locked until the connection is closed
        connection.close()


def test_upload_stores_the_brief_and_returns_202(app: FastAPI) -> None:
    files = FakeFiles()
    broker = FakeBroker()
    with TestClient(app) as client:
        campaign_id = _start(client, app, files, broker)
        response = _upload(client, campaign_id, headers={"X-Correlation-ID": "req-42"})
        campaign = client.get(f"/api/v1/campaigns/{campaign_id}", headers=_auth()).json()

    assert response.status_code == 202
    body = response.json()
    brief_id = body.pop("briefId")
    assert brief_id.startswith("brf_")
    assert body == {
        "campaignId": campaign_id,
        "filename": "brief.pdf",
        "contentType": "application/pdf",
        "sizeBytes": len(PDF),
        "analysisStatus": "ANALYSING",
    }
    assert files.calls == [
        {
            "company_id": COMPANY_ID,
            "campaign_id": campaign_id,
            "filename": "brief.pdf",
            "content_type": "application/pdf",  # canonical, not the browser's octet-stream
            "data": PDF,
        }
    ]
    assert campaign["status"] == "BRIEF_UPLOADED"
    assert _count(app, "briefs") == 1
    assert _count(app, "upload_events") == 1
    [(queue, message)] = broker.published
    assert queue == "campaign.analysis"
    assert message["messageType"] == "campaign.analysis.requested"
    assert message["taskType"] == "BRIEF_ANALYSIS"
    assert (message["jobId"], message["taskId"]) == (brief_id, brief_id)
    assert (message["campaignId"], message["companyId"]) == (campaign_id, COMPANY_ID)
    assert (message["run"], message["attempt"]) == (1, 1)
    assert message["correlationId"] == "req-42"
    assert message["input"] == {"briefFileId": "file_abc"}


def test_markdown_gets_its_canonical_type_and_a_bare_filename(app: FastAPI) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        campaign_id = _start(client, app, files)
        response = _upload(
            client, campaign_id, name="C:\\docs\\plan.md", data=b"# Plan", ctype="text/plain"
        )

    assert response.status_code == 202
    assert files.calls[0]["content_type"] == "text/markdown"
    assert files.calls[0]["filename"] == "plan.md"


def test_campaign_of_another_company_is_404(app: FastAPI) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        campaign_id = _start(client, app, files)
        response = client.post(
            f"/api/v1/campaigns/{campaign_id}/brief",
            files={"file": ("brief.pdf", PDF, "application/pdf")},
            headers=_auth(companyId="b1111111-1111-4111-8111-111111111111"),
        )

    assert response.status_code == 404
    assert files.calls == []


@pytest.mark.parametrize(
    ("name", "data", "status", "code"),
    [
        ("brief.exe", b"MZ", 415, "UNSUPPORTED_FILE_TYPE"),
        ("brief.pdf", b"not a pdf", 415, "UNSUPPORTED_FILE_TYPE"),
        ("brief.pdf", b"", 400, "VALIDATION_ERROR"),
        ("brief.pdf", b"%PDF-" + b"x" * MAX_BYTES, 413, "FILE_TOO_LARGE"),
    ],
)
def test_invalid_files_never_reach_the_file_service(
    app: FastAPI, name: str, data: bytes, status: int, code: str
) -> None:
    files = FakeFiles()
    broker = FakeBroker()
    with TestClient(app) as client:
        campaign_id = _start(client, app, files, broker)
        response = _upload(client, campaign_id, name=name, data=data)

    assert response.status_code == status
    assert response.json()["error"]["code"] == code
    assert files.calls == []
    assert broker.published == []
    assert _count(app, "upload_events") == 0


def test_missing_file_field_is_400(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _start(client, app, FakeFiles())
        response = client.post(
            f"/api/v1/campaigns/{campaign_id}/brief",
            files={"document": ("brief.pdf", PDF, "application/pdf")},
            headers=_auth(),
        )

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_file_service_down_is_503_and_records_nothing(app: FastAPI) -> None:
    files = FakeFiles(error=ServiceUnavailableError("File service unavailable.", 5))
    with TestClient(app) as client:
        campaign_id = _start(client, app, files)
        response = _upload(client, campaign_id)
        campaign = client.get(f"/api/v1/campaigns/{campaign_id}", headers=_auth()).json()

    assert response.status_code == 503
    assert response.headers["Retry-After"] == "5"
    assert campaign["status"] == "CREATED"
    assert _count(app, "briefs") == 0
    assert _count(app, "upload_events") == 0  # a failed upload does not use the quota


def test_upload_quota_is_enforced(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _start(client, app, FakeFiles())
        statuses = [_upload(client, campaign_id).status_code for _ in range(3)]

    assert statuses == [202, 202, 429]


def test_platform_admin_cannot_upload(app: FastAPI) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        campaign_id = _start(client, app, files)
        response = client.post(
            f"/api/v1/campaigns/{campaign_id}/brief",
            files={"file": ("brief.pdf", PDF, "application/pdf")},
            headers=_auth(role="platform_admin"),
        )

    assert response.status_code == 403
    assert files.calls == []


@pytest.mark.parametrize("broker", [FakeBroker(ready=False), FakeBroker(TimeoutError())])
def test_broker_down_is_503_and_records_nothing(app: FastAPI, broker: FakeBroker) -> None:
    with TestClient(app) as client:
        campaign_id = _start(client, app, FakeFiles(), broker)
        response = _upload(client, campaign_id)
        campaign = client.get(f"/api/v1/campaigns/{campaign_id}", headers=_auth()).json()

    assert response.status_code == 503
    assert response.headers["Retry-After"] == "5"
    assert campaign["status"] == "CREATED"
    assert _count(app, "briefs") == 0
    assert _count(app, "upload_events") == 0  # the user can upload again at no cost


def test_the_brief_is_stored_before_its_analysis_is_requested(app: FastAPI) -> None:
    """A fast worker answers before the upload returns: its result must find the brief."""
    broker = FakeBroker()
    exchange = broker.channel.default_exchange
    publish, stored = exchange.publish, []

    async def spy(*args, **kwargs):
        stored.append(_count(app, "briefs"))  # another connection: sees committed rows only
        return await publish(*args, **kwargs)

    exchange.publish = spy
    with TestClient(app) as client:
        campaign_id = _start(client, app, FakeFiles(), broker)
        response = _upload(client, campaign_id)

    assert response.status_code == 202
    assert stored == [1]


def test_broker_down_keeps_the_previous_brief(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _start(client, app, FakeFiles())
        first = _upload(client, campaign_id).json()["briefId"]
        app.state.broker = FakeBroker(ready=False)
        response = _upload(client, campaign_id)
        analysis = client.get(f"/api/v1/campaigns/{campaign_id}/analysis", headers=_auth()).json()
        campaign = client.get(f"/api/v1/campaigns/{campaign_id}", headers=_auth()).json()

    assert response.status_code == 503
    assert analysis["briefId"] == first
    assert campaign["status"] == "BRIEF_UPLOADED"
    assert _count(app, "upload_events") == 1
