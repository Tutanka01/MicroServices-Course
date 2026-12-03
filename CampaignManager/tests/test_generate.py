import json
import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from app.clients.auth import BrandProfile
from app.config import Settings
from app.core.errors import NotFoundError, ServiceUnavailableError
from app.main import create_app
from tests.utils.tokens import COMPANY_ID, USER_ID, generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
COMPLETE = BrandProfile("brand_v3", "Acme", "file_logo", ["#112233"])
SUMMARY = {"summary": "Launch of product X", "objectives": ["awareness"]}
ACTIVE = {"LINKEDIN": "v2", "INSTAGRAM": "v1", "TIKTOK": "v4", "WEB": "v1"}


class FakeAuth:
    def __init__(self, profile: BrandProfile | None = COMPLETE, error: Exception | None = None):
        self.profile, self.error = profile, error

    async def get_brand_profile(self, company_id: str, version: str | None = None):
        if self.error:
            raise self.error
        return self.profile

    async def aclose(self) -> None:
        pass


class FakeGuidelines:
    def __init__(self, active: dict[str, str] = ACTIVE):
        self.active = active

    async def get_active_versions(self) -> dict[str, str]:
        return self.active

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


def _campaign(client: TestClient, channels: list[str]) -> str:
    body = {"name": "Launch", "channels": channels}
    return client.post("/api/v1/campaigns", json=body, headers=_auth()).json()["campaignId"]


def _brief(app: FastAPI, campaign_id: str, status: str = "ANALYSED") -> None:
    _sql(
        app,
        "INSERT INTO briefs (id, campaign_id, company_id, file_id, filename, content_type,"
        " size_bytes, analysis_status, analysis_summary, uploaded_at)"
        " VALUES (?, ?, ?, 'file_1', 'b.pdf', 'application/pdf', 10, ?, ?,"
        " '2026-12-03 10:00:00.000000')",
        (f"brf_{status.lower()}", campaign_id, COMPANY_ID, status, json.dumps(SUMMARY)),
    )


def _setup(app: FastAPI, client: TestClient, auth=None, guidelines=None) -> None:
    app.state.auth_client = auth or FakeAuth()
    app.state.guidelines_client = guidelines or FakeGuidelines()


def _generate(client: TestClient, campaign_id: str, body: dict | None = None, **auth):
    url = f"/api/v1/campaigns/{campaign_id}/generate"
    return client.post(url, json=body or {"includeMedia": True}, headers=_auth(**auth))


def test_generate_creates_a_queued_job_with_pinned_versions(app: FastAPI) -> None:
    with TestClient(app) as client:
        _setup(app, client)
        campaign_id = _campaign(client, ["LINKEDIN", "WEB"])
        _brief(app, campaign_id)
        response = _generate(client, campaign_id)

    assert response.status_code == 202
    body = response.json()
    job_id = body["jobId"]
    assert job_id.startswith("job_")
    assert body == {
        "jobId": job_id,
        "status": "QUEUED",
        "statusUrl": f"/api/v1/campaigns/{campaign_id}/jobs/{job_id}",
    }
    job = _sql(
        app,
        "SELECT company_id, created_by, status, include_media, brand_profile_version,"
        " guideline_versions, analysis_snapshot FROM jobs WHERE id = ?",
        (job_id,),
    )[0]
    assert job[:5] == (COMPANY_ID, USER_ID, "QUEUED", 1, "brand_v3")
    assert json.loads(job[5]) == {"LINKEDIN": "v2", "WEB": "v1"}  # only the campaign channels
    assert json.loads(job[6]) == SUMMARY
    tasks = _sql(
        app,
        "SELECT task_type, channel, asset_kind, status, attempt, run, company_id"
        " FROM tasks WHERE job_id = ? ORDER BY rowid",
        (job_id,),
    )
    assert [t[:3] for t in tasks] == [
        ("TEXT_GENERATION", "LINKEDIN", "POST"),
        ("TEXT_GENERATION", "LINKEDIN", "ARTICLE"),
        ("MEDIA_GENERATION", "LINKEDIN", "IMAGE"),
        ("TEXT_GENERATION", "WEB", "BLOG_ARTICLE"),
        ("TEXT_GENERATION", "WEB", "META_DESCRIPTION"),
        ("MEDIA_GENERATION", "WEB", "IMAGE"),
    ]
    assert {t[3:] for t in tasks} == {("PENDING", 0, 1, COMPANY_ID)}


def test_without_media_and_without_body_only_text_tasks(app: FastAPI) -> None:
    with TestClient(app) as client:
        _setup(app, client)
        campaign_id = _campaign(client, ["LINKEDIN"])
        _brief(app, campaign_id)
        response = client.post(f"/api/v1/campaigns/{campaign_id}/generate", headers=_auth())

    assert response.status_code == 202
    assert _sql(app, "SELECT count(*) FROM tasks")[0][0] == 2


@pytest.mark.parametrize("brief_status", [None, "PENDING", "ANALYSING", "FAILED"])
def test_brief_not_analysed_is_409(app: FastAPI, brief_status: str | None) -> None:
    with TestClient(app) as client:
        _setup(app, client)
        campaign_id = _campaign(client, ["WEB"])
        if brief_status:
            _brief(app, campaign_id, brief_status)
        response = _generate(client, campaign_id)

    assert response.status_code == 409
    assert response.json()["error"]["code"] == "CONFLICT"
    assert _sql(app, "SELECT count(*) FROM jobs")[0][0] == 0


@pytest.mark.parametrize(
    "auth",
    [
        FakeAuth(profile=BrandProfile("v1", "Acme", None, ["#000000"])),
        FakeAuth(profile=BrandProfile("v1", None, "file_logo", ["#000000"])),
        FakeAuth(profile=BrandProfile("v1", "Acme", "file_logo", [])),
        FakeAuth(error=NotFoundError("Resource not found.")),
    ],
)
def test_incomplete_brand_profile_is_409(app: FastAPI, auth: FakeAuth) -> None:
    with TestClient(app) as client:
        _setup(app, client, auth=auth)
        campaign_id = _campaign(client, ["WEB"])
        _brief(app, campaign_id)
        response = _generate(client, campaign_id)

    assert response.status_code == 409
    assert response.json()["error"]["message"] == "The brand profile is incomplete."


def test_channel_without_active_guidelines_is_409(app: FastAPI) -> None:
    with TestClient(app) as client:
        _setup(app, client, guidelines=FakeGuidelines({"WEB": "v1"}))
        campaign_id = _campaign(client, ["WEB", "TIKTOK"])
        _brief(app, campaign_id)
        response = _generate(client, campaign_id)

    assert response.status_code == 409
    assert "TIKTOK" in response.json()["error"]["message"]


def test_auth_down_is_503_and_creates_nothing(app: FastAPI) -> None:
    down = FakeAuth(error=ServiceUnavailableError("Auth service unavailable.", 5))
    with TestClient(app) as client:
        _setup(app, client, auth=down)
        campaign_id = _campaign(client, ["WEB"])
        _brief(app, campaign_id)
        response = _generate(client, campaign_id)

    assert response.status_code == 503
    assert _sql(app, "SELECT count(*) FROM jobs")[0][0] == 0


def test_campaign_of_another_company_is_404(app: FastAPI) -> None:
    with TestClient(app) as client:
        _setup(app, client)
        campaign_id = _campaign(client, ["WEB"])
        _brief(app, campaign_id)
        response = _generate(client, campaign_id, companyId="b1111111-1111-4111-8111-111111111111")

    assert response.status_code == 404


def test_platform_admin_cannot_generate(app: FastAPI) -> None:
    with TestClient(app) as client:
        _setup(app, client)
        campaign_id = _campaign(client, ["WEB"])
        response = _generate(client, campaign_id, role="platform_admin")

    assert response.status_code == 403
