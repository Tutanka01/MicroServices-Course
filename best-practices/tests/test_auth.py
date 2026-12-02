"""Tests for JWT validation and roles, following auth-service/JWT_CONTRACT.md."""

import base64
import hashlib
import hmac
import json
import time

import pytest

from app.auth import PLATFORM_COMPANY_ID, CurrentUser, require_roles
from app.errors import ApiError
from tests.conftest import create_key_pair

URL = "/api/v1/guidelines/LINKEDIN"


def call_with_token(client, token):
    return client.get(URL, headers={"Authorization": f"Bearer {token}"})


def assert_invalid_token(response):
    """Every token problem gets the same 401 answer, with no hints."""
    assert response.status_code == 401
    assert response.json()["error"] == {
        "code": "INVALID_TOKEN",
        "message": "The access token is missing or invalid.",
    }


def base64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


# --- Valid tokens ---


def test_marketing_user_token_is_accepted(client, make_token):
    assert call_with_token(client, make_token("marketing_user")).status_code == 200


def test_platform_admin_token_is_accepted(client, make_token):
    assert call_with_token(client, make_token("platform_admin")).status_code == 200


# --- Missing or badly sent tokens ---


def test_request_without_token_returns_401(client):
    assert_invalid_token(client.get(URL))


def test_token_with_another_scheme_returns_401(client, make_token):
    response = client.get(URL, headers={"Authorization": f"Basic {make_token()}"})

    assert_invalid_token(response)


def test_text_that_is_not_a_token_returns_401(client):
    assert_invalid_token(call_with_token(client, "hello"))


# --- Tokens that fail the contract checks ---


def test_expired_token_returns_401(client, make_token):
    past = int(time.time()) - 3600
    token = make_token(changes={"iat": past - 2700, "exp": past})

    assert_invalid_token(call_with_token(client, token))


def test_token_signed_with_another_key_returns_401(client, make_token):
    attacker_private_key, _ = create_key_pair()

    assert_invalid_token(call_with_token(client, make_token(private_key=attacker_private_key)))


def test_wrong_issuer_returns_401(client, make_token):
    assert_invalid_token(call_with_token(client, make_token(changes={"iss": "someone-else"})))


def test_wrong_audience_returns_401(client, make_token):
    assert_invalid_token(call_with_token(client, make_token(changes={"aud": "another-api"})))


@pytest.mark.parametrize("claim", ["userId", "companyId", "role", "exp", "iat", "iss", "aud"])
def test_token_without_a_required_claim_returns_401(client, make_token, claim):
    assert_invalid_token(call_with_token(client, make_token(remove=[claim])))


def test_unknown_key_id_returns_401(client, make_token):
    assert_invalid_token(call_with_token(client, make_token(kid="../../etc/passwd")))


def test_unknown_role_returns_401(client, make_token):
    assert_invalid_token(call_with_token(client, make_token(role="superuser")))


def test_marketing_user_with_the_platform_company_returns_401(client, make_token):
    token = make_token(changes={"companyId": PLATFORM_COMPANY_ID})

    assert_invalid_token(call_with_token(client, token))


# --- Classic JWT attacks ---


def test_unsigned_token_with_alg_none_returns_401(client, make_token):
    _header, payload, _signature = make_token().split(".")
    none_header = base64url(json.dumps({"alg": "none", "typ": "JWT", "kid": "auth-key-1"}).encode())

    assert_invalid_token(call_with_token(client, f"{none_header}.{payload}."))


def test_hs256_token_signed_with_the_public_key_returns_401(client, make_token, key_pair):
    # Algorithm confusion attack: the public key is not secret, so an attacker
    # could use it as an HMAC password if the service trusted the token's "alg".
    _, public_pem = key_pair
    _header, payload, _signature = make_token().split(".")
    hs_header = base64url(json.dumps({"alg": "HS256", "typ": "JWT", "kid": "auth-key-1"}).encode())
    signature = hmac.new(public_pem, f"{hs_header}.{payload}".encode(), hashlib.sha256).digest()

    assert_invalid_token(call_with_token(client, f"{hs_header}.{payload}.{base64url(signature)}"))


# --- Roles and configuration ---


def test_role_not_allowed_returns_403():
    check_role = require_roles("platform_admin")
    user = CurrentUser(user_id="u1", company_id="c1", role="marketing_user")

    with pytest.raises(ApiError) as error:
        check_role(user)

    assert error.value.status_code == 403
    assert error.value.code == "INSUFFICIENT_ROLE"


def test_missing_public_key_file_returns_503(client, make_token, monkeypatch, tmp_path):
    monkeypatch.setenv("JWT_PUBLIC_KEY_PATH", str(tmp_path / "does_not_exist.pem"))

    response = call_with_token(client, make_token())

    assert response.status_code == 503
    assert response.json()["error"]["code"] == "SERVICE_UNAVAILABLE"