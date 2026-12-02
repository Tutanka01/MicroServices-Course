"""Tests for the GET guidelines endpoint."""

import pytest
from fastapi.testclient import TestClient

from app.main import app


@pytest.fixture
def client(tmp_path, monkeypatch):
    """A test client with its own temporary database, seeded with v1."""
    monkeypatch.setenv("DATABASE_PATH", str(tmp_path / "test.sqlite3"))
    with TestClient(app) as test_client:
        yield test_client


def test_returns_the_active_guideline_of_a_channel(client):
    response = client.get("/api/v1/guidelines/LINKEDIN")

    assert response.status_code == 200
    body = response.json()
    assert body["channel"] == "LINKEDIN"
    assert body["version"] == "v1"
    assert body["active"] is True
    assert body["formatSpecifications"]["post"]["maxChars"] == 3000


def test_returns_a_pinned_version(client):
    response = client.get("/api/v1/guidelines/WEB?version=v1")

    assert response.status_code == 200
    assert response.json()["version"] == "v1"


def test_unknown_channel_returns_400(client):
    response = client.get("/api/v1/guidelines/FACEBOOK")

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_invalid_version_format_returns_400(client):
    response = client.get("/api/v1/guidelines/LINKEDIN?version=2")

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_version_that_does_not_exist_returns_404(client):
    response = client.get("/api/v1/guidelines/LINKEDIN?version=v99")

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"


def test_error_returns_the_correlation_id_sent_by_the_caller(client):
    response = client.get(
        "/api/v1/guidelines/LINKEDIN?version=v99",
        headers={"X-Correlation-ID": "test-123"},
    )

    assert response.json()["correlationId"] == "test-123"
    assert response.headers["X-Correlation-ID"] == "test-123"