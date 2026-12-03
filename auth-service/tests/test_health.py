"""Tests for the health check endpoints."""

import os

from fastapi.testclient import TestClient

from app.main import app


def test_health_live_returns_up():
    client = TestClient(app)

    response = client.get("/health/live")

    assert response.status_code == 200
    assert response.json() == {"status": "UP"}


def test_health_ready_returns_up_when_database_and_key_work(client):
    response = client.get("/health/ready")

    assert response.status_code == 200
    assert response.json() == {"status": "UP", "checks": {"database": "UP", "signingKey": "UP"}}


def test_health_ready_returns_503_when_the_database_is_broken(client, database_path):
    # Replace the database with a file that is not a database at all
    for suffix in ("", "-wal", "-shm"):
        if os.path.exists(database_path + suffix):
            os.remove(database_path + suffix)
    with open(database_path, "w") as broken:
        broken.write("this is not a database")

    response = client.get("/health/ready")

    assert response.status_code == 503
    assert response.json()["status"] == "DOWN"
    assert response.json()["checks"]["database"] == "DOWN"
