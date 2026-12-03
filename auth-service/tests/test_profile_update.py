"""Tests for PUT /api/v1/company/profile (new versions and logo check)."""

import pytest

import app.main
from app.db import connect
from app.files import LogoCheck

URL = "/api/v1/company/profile"
LOGO_ID = "file_" + "a" * 26
NEW_PROFILE = {
    "name": "Acme Corp",
    "colours": ["#ff6600", "#003366"],
    "mission": "Make marketing simple.",
    "vision": "Every company with a clear voice.",
    "background": "Founded in 2020.",
}


@pytest.fixture
def logo_calls(monkeypatch):
    """Replace the File Service with a fake one. Tests choose its answer in logo_calls.answer."""

    class FakeFileService:
        def __init__(self):
            self.answer = LogoCheck.VALID
            self.calls = []

        def __call__(self, file_service_url, file_id, company_id):
            self.calls.append((file_id, company_id))
            return self.answer

    fake = FakeFileService()
    monkeypatch.setattr(app.main, "check_logo", fake)
    return fake


def count_versions(database_path, company_id):
    connection = connect(database_path)
    count = connection.execute(
        "SELECT COUNT(*) FROM brand_profile_versions WHERE company_id = ?", (company_id,)
    ).fetchone()[0]
    connection.close()
    return count


def test_update_creates_brand_v2_and_keeps_v1(client, register_and_login, database_path):
    account, headers = register_and_login()

    response = client.put(URL, json=NEW_PROFILE, headers=headers)

    assert response.status_code == 200
    body = response.json()
    assert body["version"] == "brand_v2"
    assert body["name"] == "Acme Corp"
    assert body["colours"] == ["#FF6600", "#003366"]  # saved in capital letters
    assert body["mission"] == "Make marketing simple."
    assert client.get(URL, headers=headers).json()["version"] == "brand_v2"
    connection = connect(database_path)
    v1 = connection.execute(
        "SELECT name, is_current FROM brand_profile_versions WHERE company_id = ? AND version = 'brand_v1'",
        (account["companyId"],),
    ).fetchone()
    connection.close()
    assert (v1["name"], v1["is_current"]) == ("Acme", 0)  # v1 is kept, unchanged


def test_each_save_adds_one_version(client, register_and_login):
    _, headers = register_and_login()

    client.put(URL, json=NEW_PROFILE, headers=headers)
    response = client.put(URL, json={**NEW_PROFILE, "name": "Acme Again"}, headers=headers)

    assert response.json()["version"] == "brand_v3"


def test_update_only_changes_the_callers_company(client, register_and_login):
    _, acme_headers = register_and_login("ana@acme.test", "Acme")
    _, globex_headers = register_and_login("bob@globex.test", "Globex")

    client.put(URL, json=NEW_PROFILE, headers=acme_headers)

    globex = client.get(URL, headers=globex_headers).json()
    assert (globex["name"], globex["version"]) == ("Globex", "brand_v1")


def test_valid_logo_is_checked_with_the_company_from_the_token(client, register_and_login, logo_calls):
    account, headers = register_and_login()

    response = client.put(URL, json={**NEW_PROFILE, "logoFileId": LOGO_ID}, headers=headers)

    assert response.status_code == 200
    assert response.json()["logoFileId"] == LOGO_ID
    assert logo_calls.calls == [(LOGO_ID, account["companyId"])]


def test_unchanged_logo_is_not_checked_again(client, register_and_login, logo_calls):
    _, headers = register_and_login()
    client.put(URL, json={**NEW_PROFILE, "logoFileId": LOGO_ID}, headers=headers)

    client.put(URL, json={**NEW_PROFILE, "name": "Acme 2", "logoFileId": LOGO_ID}, headers=headers)

    assert len(logo_calls.calls) == 1


def test_invalid_logo_returns_400_and_saves_nothing(client, register_and_login, logo_calls, database_path):
    account, headers = register_and_login()
    logo_calls.answer = LogoCheck.INVALID

    response = client.put(URL, json={**NEW_PROFILE, "logoFileId": LOGO_ID}, headers=headers)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"
    assert count_versions(database_path, account["companyId"]) == 1


def test_file_service_down_returns_503_and_saves_nothing(client, register_and_login, logo_calls, database_path):
    account, headers = register_and_login()
    logo_calls.answer = LogoCheck.UNAVAILABLE

    response = client.put(URL, json={**NEW_PROFILE, "logoFileId": LOGO_ID}, headers=headers)

    assert response.status_code == 503
    assert response.json()["error"]["code"] == "SERVICE_UNAVAILABLE"
    assert count_versions(database_path, account["companyId"]) == 1


@pytest.mark.parametrize(
    "changes",
    [
        {"name": "   "},
        {"colours": ["orange"]},
        {"colours": ["#FFF"]},
        {"colours": ["#000000"] * 11},
        {"mission": "x" * 2001},
        {"logoFileId": "../../etc/passwd"},
        {"logoFileId": "file_TOOSHORT"},
    ],
)
def test_invalid_values_return_400(client, register_and_login, logo_calls, changes):
    _, headers = register_and_login()

    response = client.put(URL, json={**NEW_PROFILE, **changes}, headers=headers)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"
    assert logo_calls.calls == []  # the File Service is never called with a bad id


def test_platform_admin_gets_403(client, make_token):
    token = make_token(role="platform_admin")

    response = client.put(URL, json=NEW_PROFILE, headers={"Authorization": f"Bearer {token}"})

    assert response.status_code == 403


def test_missing_token_returns_401(client):
    assert client.put(URL, json=NEW_PROFILE).status_code == 401


def test_unknown_company_returns_404(client, make_token):
    response = client.put(URL, json=NEW_PROFILE, headers={"Authorization": f"Bearer {make_token()}"})

    assert response.status_code == 404