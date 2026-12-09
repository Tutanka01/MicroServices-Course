"""Tests for POST /api/v1/auth/login and the tokens it returns."""

import time

import jwt
import pytest
from fastapi.testclient import TestClient

from app.main import app
from app.tokens import PrivateKeyNotFound

URL = "/api/v1/auth/login"
EMAIL = "ana@acme.test"
PASSWORD = "a-long-enough-password"


@pytest.fixture
def account(client):
    """Register one marketing user and return its ids."""
    body = {"email": EMAIL, "password": PASSWORD, "companyName": "Acme", "fullName": "Ana Test"}
    return client.post("/api/v1/auth/register", json=body).json()


@pytest.fixture
def public_key(keys_folder):
    return (keys_folder / "jwt_public.pem").read_text()


def check_token(token, public_key):
    """Validate the token the way the other services do (JWT_CONTRACT.md)."""
    return jwt.decode(
        token,
        public_key,
        algorithms=["RS256"],
        issuer="brightfield-auth",
        audience="brightfield-api",
        options={"require": ["userId", "companyId", "role", "iat", "exp", "iss", "aud"]},
    )


def test_login_returns_a_token_with_the_contract_claims(client, account, public_key):
    response = client.post(URL, json={"email": EMAIL, "password": PASSWORD})

    assert response.status_code == 200
    body = response.json()
    assert body["tokenType"] == "Bearer"
    assert body["expiresIn"] == 45 * 60
    claims = check_token(body["accessToken"], public_key)
    assert claims["userId"] == account["userId"]
    assert claims["companyId"] == account["companyId"]
    assert claims["role"] == "marketing_user"
    assert claims["exp"] - claims["iat"] == 45 * 60
    assert abs(claims["iat"] - time.time()) < 60


def test_token_header_has_rs256_and_the_key_id(client, account):
    token = client.post(URL, json={"email": EMAIL, "password": PASSWORD}).json()["accessToken"]

    header = jwt.get_unverified_header(token)

    assert header == {"alg": "RS256", "typ": "JWT", "kid": "auth-key-1"}


def test_token_never_contains_the_password_or_the_email(client, account):
    token = client.post(URL, json={"email": EMAIL, "password": PASSWORD}).json()["accessToken"]

    claims = jwt.decode(token, options={"verify_signature": False})

    assert PASSWORD not in str(claims)
    assert EMAIL not in str(claims)


def test_email_is_not_case_sensitive(client, account):
    response = client.post(URL, json={"email": "  ANA@Acme.TEST ", "password": PASSWORD})

    assert response.status_code == 200


def test_wrong_password_and_unknown_email_get_the_same_answer(client, account):
    wrong_password = client.post(URL, json={"email": EMAIL, "password": "not-the-password"})
    unknown_email = client.post(URL, json={"email": "nobody@acme.test", "password": PASSWORD})

    assert wrong_password.status_code == unknown_email.status_code == 401
    assert wrong_password.json()["error"] == unknown_email.json()["error"]
    assert wrong_password.json()["error"]["code"] == "INVALID_CREDENTIALS"


def test_password_is_case_sensitive(client, account):
    response = client.post(URL, json={"email": EMAIL, "password": PASSWORD.upper()})

    assert response.status_code == 401


@pytest.mark.parametrize(
    "body",
    [
        {"email": EMAIL},
        {"password": PASSWORD},
        {"email": "not-an-email", "password": PASSWORD},
        {"email": EMAIL, "password": ""},
        {"email": EMAIL, "password": "ñ" * 40},
    ],
)
def test_invalid_body_returns_400(client, body):
    response = client.post(URL, json=body)

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_public_key_endpoint_returns_the_key_that_checks_the_tokens(client, account):
    token = client.post(URL, json={"email": EMAIL, "password": PASSWORD}).json()["accessToken"]

    response = client.get("/internal/v1/auth/public-key")

    assert response.status_code == 200
    body = response.json()
    assert body["kid"] == "auth-key-1"
    assert body["algorithm"] == "RS256"
    assert "PRIVATE" not in body["publicKeyPem"]
    assert check_token(token, body["publicKeyPem"])["userId"] == account["userId"]


def test_service_does_not_start_without_the_private_key(database_path, tmp_path, monkeypatch):
    monkeypatch.setenv("DATABASE_PATH", database_path)
    monkeypatch.setenv("JWT_PRIVATE_KEY_PATH", str(tmp_path / "missing.pem"))

    with pytest.raises(PrivateKeyNotFound):
        with TestClient(app):
            pass