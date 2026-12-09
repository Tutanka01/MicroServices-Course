import json
import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from app.config import Settings
from app.core.security import PLATFORM_COMPANY_ID
from app.main import create_app
from tests.utils.tokens import COMPANY_ID, USER_ID, generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
URL = "/api/v1/campaigns"


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def _auth(**overrides: object) -> dict:
    return {"Authorization": f"Bearer {make_token(PRIVATE, **overrides)}"}


def test_create_campaign_returns_201(app: FastAPI) -> None:
    body = {"name": "Spring launch", "channels": ["LINKEDIN", "WEB"]}

    with TestClient(app) as client:
        response = client.post(URL, json=body, headers=_auth())

    assert response.status_code == 201
    data = response.json()
    assert data.pop("campaignId").startswith("cmp_")
    assert data.pop("createdAt")
    assert data == {
        "name": "Spring launch",
        "channels": ["LINKEDIN", "WEB"],
        "status": "CREATED",
        "latestJob": None,
    }


@pytest.mark.parametrize(
    "body",
    [
        {"name": "x", "channels": []},
        {"name": "x", "channels": ["FAX"]},
        {"name": "", "channels": ["WEB"]},
        {"name": "   ", "channels": ["WEB"]},
        {"name": "x" * 201, "channels": ["WEB"]},
        {"channels": ["WEB"]},
    ],
)
def test_invalid_body_is_400(app: FastAPI, body: dict) -> None:
    with TestClient(app) as client:
        response = client.post(URL, json=body, headers=_auth())

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_without_token_is_401(app: FastAPI) -> None:
    with TestClient(app) as client:
        response = client.post(URL, json={"name": "x", "channels": ["WEB"]})

    assert response.status_code == 401


def test_platform_admin_is_403(app: FastAPI) -> None:
    headers = _auth(role="platform_admin", companyId=PLATFORM_COMPANY_ID)

    with TestClient(app) as client:
        response = client.post(URL, json={"name": "x", "channels": ["WEB"]}, headers=headers)

    assert response.status_code == 403


def test_duplicate_channels_are_removed_keeping_order(app: FastAPI) -> None:
    body = {"name": "x", "channels": ["WEB", "LINKEDIN", "WEB"]}

    with TestClient(app) as client:
        response = client.post(URL, json=body, headers=_auth())

    assert response.json()["channels"] == ["WEB", "LINKEDIN"]


def test_company_and_user_come_from_the_token_not_the_body(app: FastAPI) -> None:
    body = {"name": "x", "channels": ["WEB"], "companyId": "other", "createdBy": "other"}

    with TestClient(app) as client:
        assert client.post(URL, json=body, headers=_auth()).status_code == 201
        connection = sqlite3.connect(make_url(app.state.settings.database_url).database)
        try:
            rows = connection.execute(
                "SELECT company_id, created_by, status, channels FROM campaigns"
            ).fetchall()
        finally:
            connection.close()

    assert [(r[0], r[1], r[2], json.loads(r[3])) for r in rows] == [
        (COMPANY_ID, USER_ID, "CREATED", ["WEB"])
    ]
