import asyncio

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from app.api import health
from app.main import create_app


@pytest.fixture
def app() -> FastAPI:
    return create_app()


async def _passing() -> bool:
    return True


async def _failing() -> bool:
    return False


async def _raising() -> bool:
    raise ConnectionError("broker unreachable")


async def _slow() -> bool:
    await asyncio.sleep(1)
    return True


def test_live_returns_ok(app: FastAPI) -> None:
    with TestClient(app) as client:
        response = client.get("/health/live")

    assert response.status_code == 200
    assert response.json() == {"status": "ok"}


def test_ready_with_only_the_database_check_is_ready(app: FastAPI) -> None:
    with TestClient(app) as client:
        response = client.get("/health/ready")

    assert response.status_code == 200
    assert response.json() == {"status": "ready", "checks": {"database": "ok"}}


def test_ready_when_all_checks_pass(app: FastAPI) -> None:
    health.add_readiness_check(app, "database", _passing)
    health.add_readiness_check(app, "broker", _passing)

    with TestClient(app) as client:
        response = client.get("/health/ready")

    assert response.status_code == 200
    assert response.json()["checks"] == {"database": "ok", "broker": "ok"}


@pytest.mark.parametrize("failing_check", [_failing, _raising])
def test_not_ready_when_a_check_fails(app: FastAPI, failing_check) -> None:
    health.add_readiness_check(app, "database", _passing)
    health.add_readiness_check(app, "broker", failing_check)

    with TestClient(app) as client:
        response = client.get("/health/ready")

    assert response.status_code == 503
    assert response.json() == {
        "status": "not_ready",
        "checks": {"database": "ok", "broker": "failed"},
    }


def test_not_ready_when_a_check_times_out(app: FastAPI, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(health, "CHECK_TIMEOUT_S", 0.05)
    health.add_readiness_check(app, "broker", _slow)

    with TestClient(app) as client:
        response = client.get("/health/ready")

    assert response.status_code == 503
    assert response.json()["checks"]["broker"] == "failed"
