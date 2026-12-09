import json
import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from prometheus_client import REGISTRY
from sqlalchemy.engine import make_url

from app.config import Settings
from app.main import create_app
from tests.utils.fakes import SUMMARY, FakeAuth, FakeGuidelines
from tests.utils.tokens import COMPANY_ID, generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
CAMPAIGN_ROUTE = "/api/v1/campaigns/{campaign_id}"


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def _auth() -> dict:
    return {"Authorization": f"Bearer {make_token(PRIVATE)}"}


def _value(name: str, **labels: str) -> float:
    """Current value of a sample; 0 when it was never recorded."""
    return REGISTRY.get_sample_value(name, labels) or 0.0


def _ready_campaign(app: FastAPI, client: TestClient) -> str:
    app.state.auth_client = FakeAuth()
    app.state.guidelines_client = FakeGuidelines()
    body = {"name": "Launch", "channels": ["WEB"]}
    campaign_id = client.post("/api/v1/campaigns", json=body, headers=_auth()).json()["campaignId"]
    connection = sqlite3.connect(make_url(app.state.settings.database_url).database)
    try:
        connection.execute(
            "INSERT INTO briefs (id, campaign_id, company_id, file_id, filename, content_type,"
            " size_bytes, analysis_status, analysis_summary, uploaded_at)"
            " VALUES (?, ?, ?, 'file_1', 'b.pdf', 'application/pdf', 10, 'ANALYSED', ?,"
            " '2026-12-03 10:00:00.000000')",
            (f"brf_{campaign_id}", campaign_id, COMPANY_ID, json.dumps(SUMMARY)),
        )
        connection.commit()
    finally:  # Windows keeps the file locked until the connection is closed
        connection.close()
    return campaign_id


def test_metrics_endpoint_uses_the_prometheus_format(app: FastAPI) -> None:
    with TestClient(app) as client:
        client.get("/health/live")
        response = client.get("/metrics")

    assert response.status_code == 200
    assert response.headers["content-type"].startswith("text/plain")
    assert "http_requests_total" in response.text
    assert "http_request_duration_seconds_bucket" in response.text


def test_requests_are_labelled_by_route_template_not_by_id(app: FastAPI) -> None:
    labels = {"method": "GET", "route": CAMPAIGN_ROUTE, "status": "404"}
    before = _value("http_requests_total", **labels)
    with TestClient(app) as client:
        client.get("/api/v1/campaigns/cmp_does_not_exist", headers=_auth())
        text = client.get("/metrics").text

    assert _value("http_requests_total", **labels) == before + 1
    assert "cmp_does_not_exist" not in text
    assert _value("http_request_duration_seconds_count", method="GET", route=CAMPAIGN_ROUTE) > 0


def test_unknown_paths_share_one_label(app: FastAPI) -> None:
    labels = {"method": "GET", "route": "unmatched", "status": "404"}
    before = _value("http_requests_total", **labels)
    with TestClient(app) as client:
        client.get("/no/such/path/123")

    assert _value("http_requests_total", **labels) == before + 1


def test_job_counters_and_gauges(app: FastAPI) -> None:
    created = _value("jobs_created_total")
    replays = _value("idempotent_replays_total")
    with TestClient(app) as client:
        campaign_id = _ready_campaign(app, client)
        headers = {**_auth(), "Idempotency-Key": "metrics-1"}
        url = f"/api/v1/campaigns/{campaign_id}/generate"
        client.post(url, json={}, headers=headers)
        client.post(url, json={}, headers=headers)  # replay: no new job
        client.get("/metrics")

    assert _value("jobs_created_total") == created + 1
    assert _value("idempotent_replays_total") == replays + 1
    assert _value("jobs", status="QUEUED") == 1
    assert _value("jobs", status="RUNNING") == 0
