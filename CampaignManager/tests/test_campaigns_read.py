import sqlite3

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from app.config import Settings
from app.core.security import PLATFORM_COMPANY_ID
from app.main import create_app
from tests.utils.tokens import generate_keypair, make_token

PRIVATE, PUBLIC = generate_keypair()
URL = "/api/v1/campaigns"
COMPANY_A = "aaaaaaaa-0000-0000-0000-000000000001"
COMPANY_B = "bbbbbbbb-0000-0000-0000-000000000002"


@pytest.fixture
def app() -> FastAPI:
    return create_app(Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None))


def _auth(company_id: str = COMPANY_A, **overrides: object) -> dict:
    token = make_token(PRIVATE, companyId=company_id, **overrides)
    return {"Authorization": f"Bearer {token}"}


def _create(client: TestClient, name: str, company_id: str = COMPANY_A) -> str:
    response = client.post(URL, json={"name": name, "channels": ["WEB"]}, headers=_auth(company_id))
    return response.json()["campaignId"]


def _set_created_at(app: FastAPI, values: dict[str, str]) -> None:
    """Fix created_at per campaign name: the Windows clock repeats values between calls."""
    connection = sqlite3.connect(make_url(app.state.settings.database_url).database)
    try:
        with connection:
            for name, created_at in values.items():
                connection.execute(
                    "UPDATE campaigns SET created_at = ? WHERE name = ?", (created_at, name)
                )
    finally:
        connection.close()


def test_owner_gets_the_campaign(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _create(client, "Mine")

        response = client.get(f"{URL}/{campaign_id}", headers=_auth())

    assert response.status_code == 200
    body = response.json()
    assert body.pop("createdAt")
    assert body == {
        "campaignId": campaign_id,
        "name": "Mine",
        "channels": ["WEB"],
        "status": "CREATED",
        "latestJob": None,
    }


def test_other_company_gets_404_identical_to_a_missing_campaign(app: FastAPI) -> None:
    with TestClient(app) as client:
        campaign_id = _create(client, "Secret", COMPANY_A)

        foreign = client.get(f"{URL}/{campaign_id}", headers=_auth(COMPANY_B))
        missing = client.get(f"{URL}/cmp_doesnotexist", headers=_auth(COMPANY_B))

    assert foreign.status_code == missing.status_code == 404
    assert foreign.json()["error"] == missing.json()["error"]
    assert foreign.json()["error"]["code"] == "RESOURCE_NOT_FOUND"


def test_list_only_returns_the_callers_company(app: FastAPI) -> None:
    with TestClient(app) as client:
        _create(client, "A1", COMPANY_A)
        _create(client, "B1", COMPANY_B)

        listing_a = client.get(URL, headers=_auth(COMPANY_A)).json()
        listing_b = client.get(URL, headers=_auth(COMPANY_B)).json()

    assert [c["name"] for c in listing_a["items"]] == ["A1"]
    assert [c["name"] for c in listing_b["items"]] == ["B1"]
    assert listing_a["total"] == listing_b["total"] == 1


def test_pagination_counts_and_newest_first(app: FastAPI) -> None:
    with TestClient(app) as client:
        for number in range(5):
            _create(client, f"c{number}")
        _set_created_at(app, {f"c{n}": f"2026-01-01 00:00:0{n}.000000" for n in range(5)})

        pages = [
            client.get(URL, params={"page": page, "pageSize": 2}, headers=_auth()).json()
            for page in (1, 2, 3, 4)
        ]

    assert [len(p["items"]) for p in pages] == [2, 2, 1, 0]
    assert all(p["total"] == 5 and p["pageSize"] == 2 for p in pages)
    assert [p["page"] for p in pages] == [1, 2, 3, 4]
    names = [c["name"] for p in pages for c in p["items"]]
    assert names == ["c4", "c3", "c2", "c1", "c0"]


@pytest.mark.parametrize(
    "params", [{"page": 0}, {"page": 100_001}, {"pageSize": 0}, {"pageSize": 101}]
)
def test_invalid_pagination_is_400(app: FastAPI, params: dict) -> None:
    with TestClient(app) as client:
        response = client.get(URL, params=params, headers=_auth())

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_without_token_is_401(app: FastAPI) -> None:
    with TestClient(app) as client:
        assert client.get(URL).status_code == 401
        assert client.get(f"{URL}/cmp_x").status_code == 401


def test_platform_admin_is_403(app: FastAPI) -> None:
    headers = _auth(PLATFORM_COMPANY_ID, role="platform_admin")

    with TestClient(app) as client:
        assert client.get(URL, headers=headers).status_code == 403
        assert client.get(f"{URL}/cmp_x", headers=headers).status_code == 403
