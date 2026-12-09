import json
import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from app.clients.files import StoredFile
from app.config import Settings
from app.main import create_app
from tests.utils.fakes import FakeBroker
from tests.utils.tokens import generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
PDF = b"%PDF-1.7\n" + b"x" * 100
OTHER_COMPANY = "b1111111-1111-4111-8111-111111111111"
SUMMARY = {"summary": "Launch of EcoBottle Pro.", "keyMessages": ["Cold for 36 hours"]}


class FakeFiles:
    async def store_brief(self, **kwargs) -> StoredFile:
        return StoredFile("file_abc", kwargs["content_type"], len(kwargs["data"]), "sha")

    async def aclose(self) -> None:
        pass


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def _auth(**overrides: object) -> dict:
    return {"Authorization": f"Bearer {make_token(PRIVATE, **overrides)}"}


def _campaign(client: TestClient, app: FastAPI) -> str:
    app.state.files_client = FakeFiles()
    app.state.broker = FakeBroker()
    body = {"name": "Launch", "channels": ["WEB"]}
    return client.post("/api/v1/campaigns", json=body, headers=_auth()).json()["campaignId"]


def _upload(client: TestClient, campaign_id: str, name: str = "brief.pdf") -> str:
    files = {"file": (name, PDF, "application/pdf")}
    response = client.post(f"/api/v1/campaigns/{campaign_id}/brief", files=files, headers=_auth())
    return response.json()["briefId"]


def _analysis(client: TestClient, campaign_id: str, **auth: object):
    return client.get(f"/api/v1/campaigns/{campaign_id}/analysis", headers=_auth(**auth))


def _set(app: FastAPI, brief_id: str, **columns: object) -> None:
    """Stand-in for the result consumer (commit 16)."""
    assignments = ", ".join(f"{name} = ?" for name in columns)
    connection = sqlite3.connect(make_url(app.state.settings.database_url).database)
    try:
        connection.execute(
            f"UPDATE briefs SET {assignments} WHERE id = ?", [*columns.values(), brief_id]
        )
        connection.commit()
    finally:  # Windows keeps the file locked until the connection is closed
        connection.close()


def test_analysing_right_after_the_upload(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _campaign(client, app)
        brief_id = _upload(client, campaign_id)
        response = _analysis(client, campaign_id)

    assert response.status_code == 200
    body = response.json()
    assert body["briefId"] == brief_id
    assert body["campaignId"] == campaign_id
    assert body["filename"] == "brief.pdf"
    assert body["status"] == "ANALYSING"
    assert body["summary"] is None
    assert body["error"] is None
    assert body["uploadedAt"]
    assert body["analysedAt"] is None


def test_analysed_returns_the_summary(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _campaign(client, app)
        brief_id = _upload(client, campaign_id)
        _set(
            app, brief_id, analysis_status="ANALYSED", analysis_summary=json.dumps(SUMMARY),
            analysed_at="2026-12-03 10:31:00.000000",
        )  # fmt: skip
        body = _analysis(client, campaign_id).json()

    assert body["status"] == "ANALYSED"
    assert body["summary"] == SUMMARY
    assert body["analysedAt"].startswith("2026-12-03T10:31:00")


def test_failed_returns_the_error_and_no_summary(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _campaign(client, app)
        brief_id = _upload(client, campaign_id)
        _set(
            app, brief_id, analysis_status="FAILED", analysis_summary=json.dumps(SUMMARY),
            analysis_error="The brief could not be read.",
        )  # fmt: skip
        body = _analysis(client, campaign_id).json()

    assert body["status"] == "FAILED"
    assert body["error"] == "The brief could not be read."
    assert body["summary"] is None


def test_the_latest_brief_wins(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _campaign(client, app)
        first = _upload(client, campaign_id, "first.pdf")
        _set(app, first, analysis_status="ANALYSED", analysis_summary=json.dumps(SUMMARY))
        second = _upload(client, campaign_id, "second.pdf")
        body = _analysis(client, campaign_id).json()

    assert body["briefId"] == second
    assert body["filename"] == "second.pdf"
    assert body["status"] == "ANALYSING"


def test_no_brief_yet_is_404(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _campaign(client, app)
        response = _analysis(client, campaign_id)

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"


def test_another_company_gets_404(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _campaign(client, app)
        _upload(client, campaign_id)
        response = _analysis(client, campaign_id, companyId=OTHER_COMPANY)

    assert response.status_code == 404
