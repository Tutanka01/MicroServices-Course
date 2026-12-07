import json
import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from app.clients.files import DownloadLink
from app.config import Settings
from app.core.errors import ServiceUnavailableError
from app.main import create_app
from tests.utils.fakes import SUMMARY, FakeAuth, FakeGuidelines
from tests.utils.tokens import COMPANY_ID, USER_ID, generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
OTHER_COMPANY = "b1111111-1111-4111-8111-111111111111"
EXPIRES = "2026-12-03T10:15:00Z"


class FakeFiles:
    def __init__(self, error: Exception | None = None) -> None:
        self.calls: list[dict] = []
        self.error = error

    async def create_download_link(self, **kwargs) -> DownloadLink:
        self.calls.append(kwargs)
        if self.error:
            raise self.error
        return DownloadLink(f"/api/v1/files/{kwargs['file_id']}/download?token=t", EXPIRES)

    async def aclose(self) -> None:
        pass


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def _auth(**overrides: object) -> dict:
    return {"Authorization": f"Bearer {make_token(PRIVATE, **overrides)}"}


def _sql(app: FastAPI, sql: str, params: tuple = ()) -> list:
    connection = sqlite3.connect(make_url(app.state.settings.database_url).database)
    try:
        rows = connection.execute(sql, params).fetchall()
        connection.commit()
        return rows
    finally:  # Windows keeps the file locked until the connection is closed
        connection.close()


def _campaign(app: FastAPI, client: TestClient, files: FakeFiles) -> str:
    app.state.auth_client = FakeAuth()
    app.state.guidelines_client = FakeGuidelines()
    app.state.files_client = files
    body = {"name": "Launch", "channels": ["WEB"]}
    campaign_id = client.post("/api/v1/campaigns", json=body, headers=_auth()).json()["campaignId"]
    _sql(
        app,
        "INSERT INTO briefs (id, campaign_id, company_id, file_id, filename, content_type,"
        " size_bytes, analysis_status, analysis_summary, uploaded_at)"
        " VALUES (?, ?, ?, 'file_1', 'b.pdf', 'application/pdf', 10, 'ANALYSED', ?,"
        " '2026-12-03 10:00:00.000000')",
        (f"brf_{campaign_id}", campaign_id, COMPANY_ID, json.dumps(SUMMARY)),
    )
    return campaign_id


def _job(
    app: FastAPI,
    client: TestClient,
    campaign_id: str,
    key: str,
    status: str = "SUCCEEDED",
    package: str | None = "file_pkg",
    finished: str = "2026-12-03 11:00:00.000000",
) -> str:
    """Create a job through the API, then mark it finished the way the consumer will."""
    job_id = client.post(
        f"/api/v1/campaigns/{campaign_id}/generate",
        json={"includeMedia": False},
        headers={**_auth(), "Idempotency-Key": key},
    ).json()["jobId"]
    _sql(
        app,
        "UPDATE jobs SET status = ?, package_file_id = ?, finished_at = ? WHERE id = ?",
        (status, package, finished, job_id),
    )
    return job_id


def _get(client: TestClient, campaign_id: str, query: str = "", **auth):
    return client.get(f"/api/v1/campaigns/{campaign_id}/package{query}", headers=_auth(**auth))


def test_returns_a_personal_link_and_the_manifest(app: FastAPI) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        campaign_id = _campaign(app, client, files)
        job_id = _job(app, client, campaign_id, "k1", status="PARTIALLY_SUCCEEDED")
        task = _sql(app, "SELECT id FROM tasks ORDER BY rowid LIMIT 1")[0][0]
        _sql(
            app,
            "UPDATE tasks SET status = 'FAILED', error_code = 'AI_PROVIDER_TIMEOUT' WHERE id = ?",
            (task,),
        )
        response = _get(client, campaign_id)

    assert response.status_code == 200
    body = response.json()
    assert body["jobId"] == job_id
    assert body["jobStatus"] == "PARTIALLY_SUCCEEDED"
    assert body["url"] == "/api/v1/files/file_pkg/download?token=t"  # relative, unchanged
    assert body["expiresAt"] == EXPIRES
    assert [(m["assetKind"], m["status"], m["errorCode"]) for m in body["manifest"]] == [
        ("BLOG_ARTICLE", "FAILED", "AI_PROVIDER_TIMEOUT"),
        ("META_DESCRIPTION", "PENDING", None),
    ]
    assert files.calls == [{"file_id": "file_pkg", "company_id": COMPANY_ID, "user_id": USER_ID}]


def test_latest_finished_job_wins_unless_job_id_is_given(app: FastAPI) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        campaign_id = _campaign(app, client, files)
        old = _job(app, client, campaign_id, "k1", package="file_old",
                   finished="2026-12-03 09:00:00.000000")  # fmt: skip
        new = _job(app, client, campaign_id, "k2", package="file_new",
                   finished="2026-12-03 12:00:00.000000")  # fmt: skip
        latest = _get(client, campaign_id).json()
        chosen = _get(client, campaign_id, f"?jobId={old}").json()

    assert latest["jobId"] == new
    assert chosen["jobId"] == old
    assert [c["file_id"] for c in files.calls] == ["file_new", "file_old"]


@pytest.mark.parametrize(
    ("status", "package"),
    [("QUEUED", None), ("RUNNING", None), ("FAILED", None), ("SUCCEEDED", None)],
)
def test_no_package_yet_is_404(app: FastAPI, status: str, package: str | None) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        campaign_id = _campaign(app, client, files)
        _job(app, client, campaign_id, "k1", status=status, package=package)
        response = _get(client, campaign_id)

    assert response.status_code == 404
    assert files.calls == []


def test_job_id_of_another_campaign_is_404(app: FastAPI) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        first = _campaign(app, client, files)
        second = _campaign(app, client, files)
        job_of_first = _job(app, client, first, "k1")
        response = _get(client, second, f"?jobId={job_of_first}")

    assert response.status_code == 404
    assert files.calls == []


def test_other_company_is_404(app: FastAPI) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        campaign_id = _campaign(app, client, files)
        _job(app, client, campaign_id, "k1")
        response = _get(client, campaign_id, companyId=OTHER_COMPANY)

    assert response.status_code == 404
    assert files.calls == []


def test_file_service_down_is_503(app: FastAPI) -> None:
    files = FakeFiles(error=ServiceUnavailableError("File service unavailable.", 5))
    with TestClient(app) as client:
        campaign_id = _campaign(app, client, files)
        _job(app, client, campaign_id, "k1")
        response = _get(client, campaign_id)

    assert response.status_code == 503
    assert response.headers["Retry-After"] == "5"


def test_platform_admin_cannot_download(app: FastAPI) -> None:
    files = FakeFiles()
    with TestClient(app) as client:
        campaign_id = _campaign(app, client, files)
        response = _get(client, campaign_id, role="platform_admin")

    assert response.status_code == 403
