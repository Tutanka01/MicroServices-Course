"""Tests for the token checks of the protected endpoints (JWT_CONTRACT.md)."""

import base64
import hashlib
import hmac
import json
import time

import jwt
import pytest
from cryptography.hazmat.primitives.asymmetric import rsa

URL = "/api/v1/company/profile"


def get_profile(client, token):
    return client.get(URL, headers={"Authorization": f"Bearer {token}"})


def assert_invalid_token(response):
    assert response.status_code == 401
    assert response.json()["error"]["code"] == "INVALID_TOKEN"


def valid_claims():
    now = int(time.time())
    return {"userId": "u1", "companyId": "c1", "role": "marketing_user", "iss": "brightfield-auth",
            "aud": "brightfield-api", "iat": now, "exp": now + 600}


def b64(data: bytes) -> bytes:
    return base64.urlsafe_b64encode(data).rstrip(b"=")


def test_missing_token_returns_401(client):
    assert_invalid_token(client.get(URL))


def test_garbage_token_returns_401(client):
    assert_invalid_token(get_profile(client, "not-a-jwt"))


def test_expired_token_returns_401(client, make_token):
    past = int(time.time()) - 3600
    token = make_token(changes={"iat": past - 2700, "exp": past})

    assert_invalid_token(get_profile(client, token))


@pytest.mark.parametrize("changes", [{"iss": "someone-else"}, {"aud": "another-api"}, {"role": "superuser"}])
def test_wrong_claim_values_return_401(client, make_token, changes):
    assert_invalid_token(get_profile(client, make_token(changes=changes)))


@pytest.mark.parametrize("claim", ["userId", "companyId", "role", "exp", "iat", "iss", "aud"])
def test_missing_claim_returns_401(client, make_token, claim):
    assert_invalid_token(get_profile(client, make_token(remove=[claim])))


def test_unknown_key_id_returns_401(client, make_token):
    assert_invalid_token(get_profile(client, make_token(kid="other-key")))


def test_token_signed_with_another_key_returns_401(client, make_token):
    other_key = rsa.generate_private_key(public_exponent=65537, key_size=2048)

    assert_invalid_token(get_profile(client, make_token(key=other_key)))


def test_alg_none_token_returns_401(client):
    token = jwt.encode(valid_claims(), key=None, algorithm="none", headers={"kid": "auth-key-1"})

    assert_invalid_token(get_profile(client, token))


def test_hs256_signed_with_the_public_key_returns_401(client, keys_folder):
    # "Algorithm confusion" attack: the public key (not secret) used as an HMAC password
    public_pem = (keys_folder / "jwt_public.pem").read_bytes()
    header = b64(json.dumps({"alg": "HS256", "typ": "JWT", "kid": "auth-key-1"}).encode())
    payload = b64(json.dumps(valid_claims()).encode())
    signature = b64(hmac.new(public_pem, header + b"." + payload, hashlib.sha256).digest())
    token = (header + b"." + payload + b"." + signature).decode()

    assert_invalid_token(get_profile(client, token))


def test_marketing_user_with_the_platform_company_returns_401(client, make_token):
    token = make_token(company_id="00000000-0000-0000-0000-000000000000")

    assert_invalid_token(get_profile(client, token))