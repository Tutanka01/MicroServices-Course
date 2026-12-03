import json
import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from app.clients.auth import BrandProfile
from app.config import Settings
from app.main import create_app
from app.services import idempotency
from tests.utils.fakes import SUMMARY, FakeAuth, FakeGuidelines
from tests.utils.tokens import COMPANY_ID, generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
OTHER_COMPANY = "b1111111-1111-4111-8111-111111111111"


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def _headers(key: str | None = "key-1", company: str = COMPANY_ID) -> dict:
    headers = {"Authorization": f"Bearer {make_token(PRIVATE, companyId=company)}"}
    if key is not None:
        headers["Idempotency-Key"] = key
    return headers


def _sql(app: FastAPI, sql: str, params: tuple = ()) -> list:
    connection = sqlite3.connect(make_url(app.state.settings.database_url).database)
    try:
        rows = connection.execute(sql, params).fetchall()
        connection.commit()
        return rows
    finally:  # Windows keeps the file locked until the connection is closed
        connection.close()


def _ready_campaign(app: FastAPI, client: TestClient, company: str = COMPANY_ID) -> str:
    """Campaign of `company` with an analysed brief, ready to generate."""
    app.state.auth_client = FakeAuth()
    app.state.guidelines_client = FakeGuidelines()
    body = {"name": "Launch", "channels": ["WEB"]}
    campaign_id = client.post(
        "/api/v1/campaigns", json=body, headers=_headers(None, company)
    ).json()["campaignId"]
    _sql(
        app,
        "INSERT INTO briefs (id, campaign_id, company_id, file_id, filename, content_type,"
        " size_bytes, analysis_status, analysis_summary, uploaded_at)"
        " VALUES (?, ?, ?, 'file_1', 'b.pdf', 'application/pdf', 10, 'ANALYSED', ?,"
        " '2026-12-03 10:00:00.000000')",
        (f"brf_{campaign_id}", campaign_id, company, json.dumps(SUMMARY)),
    )
    return campaign_id


def _generate(client: TestClient, campaign_id: str, body: dict | None = None, **headers):
    return client.post(
        f"/api/v1/campaigns/{campaign_id}/generate",
        json=body if body is not None else {"includeMedia": False},
        headers=_headers(**headers),
    )


def _jobs(app: FastAPI) -> int:
    return _sql(app, "SELECT count(*) FROM jobs")[0][0]


@pytest.mark.parametrize("key", [None, "", "has spaces", "x" * 129])
def test_missing_or_invalid_key_is_400(app: FastAPI, key: str | None) -> None:
    with TestClient(app) as client:
        campaign_id = _ready_campaign(app, client)
        response = _generate(client, campaign_id, key=key)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"
    assert _jobs(app) == 0


def test_same_key_and_body_return_the_same_job(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _ready_campaign(app, client)
        first = _generate(client, campaign_id)
        second = _generate(client, campaign_id)

    assert first.status_code == second.status_code == 202
    assert first.json() == second.json()
    assert _jobs(app) == 1


@pytest.mark.parametrize("change", ["body", "campaign"])
def test_same_key_for_another_request_is_409(app: FastAPI, change: str) -> None:
    with TestClient(app) as client:
        campaign_id = _ready_campaign(app, client)
        _generate(client, campaign_id)
        if change == "body":
            response = _generate(client, campaign_id, {"includeMedia": True})
        else:
            response = _generate(client, _ready_campaign(app, client))

    assert response.status_code == 409
    assert response.json()["error"]["code"] == "CONFLICT"
    assert _jobs(app) == 1


def test_keys_are_scoped_to_the_company(app: FastAPI) -> None:
    with TestClient(app) as client:
        mine = _generate(client, _ready_campaign(app, client))
        theirs = _generate(
            client, _ready_campaign(app, client, OTHER_COMPANY), company=OTHER_COMPANY
        )

    assert mine.status_code == theirs.status_code == 202
    assert mine.json()["jobId"] != theirs.json()["jobId"]
    assert _jobs(app) == 2


def test_expired_key_creates_a_new_job(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _ready_campaign(app, client)
        first = _generate(client, campaign_id).json()
        _sql(app, "UPDATE idempotency_keys SET created_at = '2000-01-01 00:00:00.000000'")
        second = _generate(client, campaign_id, {"includeMedia": True})

    assert second.status_code == 202
    assert second.json()["jobId"] != first["jobId"]
    assert _jobs(app) == 2
    assert _sql(app, "SELECT job_id FROM idempotency_keys") == [(second.json()["jobId"],)]


def test_a_rejected_request_does_not_use_the_key(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _ready_campaign(app, client)
        app.state.auth_client = FakeAuth(profile=BrandProfile("v1", None, None, []))
        rejected = _generate(client, campaign_id)
        app.state.auth_client = FakeAuth()
        accepted = _generate(client, campaign_id)

    assert rejected.status_code == 409
    assert accepted.status_code == 202
    assert _jobs(app) == 1


def test_concurrent_request_with_the_same_key_gets_the_winner_job(
    app: FastAPI, monkeypatch: pytest.MonkeyPatch
) -> None:
    """The second request misses the key at first, then hits the primary key on commit."""
    with TestClient(app) as client:
        campaign_id = _ready_campaign(app, client)
        winner = _generate(client, campaign_id).json()

        real_replay = idempotency.replay
        calls = {"n": 0}

        async def miss_once(*args, **kwargs):
            calls["n"] += 1
            return None if calls["n"] == 1 else await real_replay(*args, **kwargs)

        monkeypatch.setattr(idempotency, "replay", miss_once)
        loser = _generate(client, campaign_id)

    assert loser.status_code == 202
    assert loser.json() == winner
    assert _jobs(app) == 1
