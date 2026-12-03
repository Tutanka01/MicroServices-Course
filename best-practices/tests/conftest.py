"""Shared test helpers: temporary keys, test tokens and a test client.

pytest loads this file automatically. Tests sign their own tokens with a
temporary key, so they never depend on the real Auth service.
"""

import time
import uuid

import jwt
import pytest
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from fastapi.testclient import TestClient

from app.auth import AUDIENCE, ISSUER, PLATFORM_COMPANY_ID
from app.main import app


def create_key_pair() -> tuple[bytes, bytes]:
    """Create a test RSA key pair (2048 bits: smaller and faster, fine for tests)."""
    private_key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    private_pem = private_key.private_bytes(
        encoding=serialization.Encoding.PEM,
        format=serialization.PrivateFormat.PKCS8,
        encryption_algorithm=serialization.NoEncryption(),
    )
    public_pem = private_key.public_key().public_bytes(
        encoding=serialization.Encoding.PEM,
        format=serialization.PublicFormat.SubjectPublicKeyInfo,
    )
    return private_pem, public_pem


@pytest.fixture(scope="session")
def key_pair():
    """One key pair for the whole test run, playing the role of the Auth service keys."""
    return create_key_pair()


@pytest.fixture
def make_token(key_pair):
    """Return a function that creates test tokens following the JWT contract."""
    private_pem, _ = key_pair

    def _make_token(role="marketing_user", changes=None, remove=(), private_key=None, kid="auth-key-1"):
        now = int(time.time())
        claims = {
            "userId": str(uuid.uuid4()),
            "companyId": PLATFORM_COMPANY_ID if role == "platform_admin" else str(uuid.uuid4()),
            "role": role,
            "iss": ISSUER,
            "aud": AUDIENCE,
            "iat": now,
            "exp": now + 45 * 60,
        }
        claims.update(changes or {})
        for claim in remove:
            del claims[claim]
        return jwt.encode(claims, private_key or private_pem, algorithm="RS256", headers={"kid": kid})

    return _make_token


@pytest.fixture
def client(tmp_path, monkeypatch, key_pair):
    """A test client with a temporary database and the test public key."""
    _, public_pem = key_pair
    public_key_path = tmp_path / "jwt_public.pem"
    public_key_path.write_bytes(public_pem)
    monkeypatch.setenv("DATABASE_PATH", str(tmp_path / "test.sqlite3"))
    monkeypatch.setenv("JWT_PUBLIC_KEY_PATH", str(public_key_path))
    # The tests call the poller themselves, with fake pages (no real downloads)
    monkeypatch.setenv("POLLER_ENABLED", "false")
    with TestClient(app) as test_client:
        yield test_client


@pytest.fixture
def auth_headers(make_token):
    """Headers with a valid marketing_user token."""
    return {"Authorization": f"Bearer {make_token()}"}