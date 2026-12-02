"""Tests for POST /api/v1/auth/register."""

import json

import pytest

from app.db import PLATFORM_COMPANY_ID, connect
from app.passwords import verify_password

URL = "/api/v1/auth/register"
VALID_BODY = {
    "email": "Ana@Acme.test",
    "password": "a-long-enough-password",
    "companyName": "Acme",
    "fullName": "Ana Test",
}


def register(client, **changes):
    return client.post(URL, json={**VALID_BODY, **changes})


def test_register_creates_a_marketing_user(client):
    response = register(client)

    assert response.status_code == 201
    body = response.json()
    assert body["email"] == "ana@acme.test"  # saved in lowercase
    assert body["fullName"] == "Ana Test"
    assert body["role"] == "marketing_user"
    assert body["companyId"] != PLATFORM_COMPANY_ID
    assert "password" not in response.text


def test_password_is_stored_only_as_a_bcrypt_hash(client, database_path):
    register(client)

    connection = connect(database_path)
    stored = connection.execute("SELECT password_hash FROM users").fetchone()["password_hash"]
    connection.close()
    assert stored != VALID_BODY["password"]
    assert stored.startswith("$2b$")
    assert verify_password(VALID_BODY["password"], stored)


def test_register_creates_brand_profile_v1_with_the_company_name(client, database_path):
    company_id = register(client).json()["companyId"]

    connection = connect(database_path)
    profile = connection.execute(
        "SELECT version, name, colours, is_current FROM brand_profile_versions WHERE company_id = ?",
        (company_id,),
    ).fetchone()
    connection.close()
    assert profile["version"] == "brand_v1"
    assert profile["name"] == "Acme"
    assert json.loads(profile["colours"]) == []
    assert profile["is_current"] == 1


def test_same_email_returns_409_and_creates_nothing(client, database_path):
    register(client)

    response = register(client, email="ANA@acme.test", companyName="Other")

    assert response.status_code == 409
    assert response.json()["error"]["code"] == "CONFLICT"
    connection = connect(database_path)
    companies = connection.execute("SELECT COUNT(*) FROM companies").fetchone()[0]
    connection.close()
    assert companies == 2  # the platform company + Acme, no half-created "Other"


@pytest.mark.parametrize(
    "changes",
    [
        {"email": "not-an-email"},
        {"email": "ana @acme.test"},
        {"password": "short"},
        {"password": "ñ" * 40},  # 40 characters, but 80 bytes: too long for bcrypt
        {"companyName": "   "},
        {"fullName": ""},
    ],
)
def test_invalid_values_return_400(client, changes):
    response = register(client, **changes)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_missing_field_returns_400(client):
    body = {key: value for key, value in VALID_BODY.items() if key != "fullName"}

    response = client.post(URL, json=body)

    assert response.status_code == 400


def test_error_never_repeats_the_password(client):
    response = register(client, password="tiny-secret")

    assert response.status_code == 400
    assert "tiny-secret" not in response.text