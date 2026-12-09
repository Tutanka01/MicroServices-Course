"""Shared test helpers. pytest loads this file automatically."""

import time
import uuid

import jwt
import pytest
from fastapi.testclient import TestClient

from app.db import PLATFORM_COMPANY_ID
from app.main import app
from scripts.generate_keys import generate_keys


@pytest.fixture(scope="session")
def keys_folder(tmp_path_factory):
    """A test key pair, created once for all the tests (never the real keys)."""
    folder = tmp_path_factory.mktemp("keys")
    generate_keys(folder)
    return folder


@pytest.fixture
def database_path(tmp_path):
    """Path of a temporary database, different for every test."""
    return str(tmp_path / "test.sqlite3")


@pytest.fixture
def client(database_path, keys_folder, monkeypatch):
    """A test client with its own temporary database and the test keys."""
    monkeypatch.setenv("DATABASE_PATH", database_path)
    # 4 rounds = fast hashing for tests only (the service uses 12)
    monkeypatch.setenv("BCRYPT_ROUNDS", "4")
    monkeypatch.setenv("JWT_PRIVATE_KEY_PATH", str(keys_folder / "jwt_private.pem"))
    with TestClient(app) as test_client:
        yield test_client


@pytest.fixture
def make_token(keys_folder):
    """Return a function that signs test tokens, changing or removing claims on purpose."""
    private_pem = (keys_folder / "jwt_private.pem").read_bytes()

    def _make_token(role="marketing_user", company_id=None, changes=None, remove=(), key=None, kid="auth-key-1"):
        now = int(time.time())
        claims = {
            "userId": str(uuid.uuid4()),
            "companyId": company_id or (PLATFORM_COMPANY_ID if role == "platform_admin" else str(uuid.uuid4())),
            "role": role,
            "iss": "brightfield-auth",
            "aud": "brightfield-api",
            "iat": now,
            "exp": now + 45 * 60,
        }
        claims.update(changes or {})
        for claim in remove:
            del claims[claim]
        return jwt.encode(claims, key or private_pem, algorithm="RS256", headers={"kid": kid})

    return _make_token


@pytest.fixture
def register_and_login(client):
    """Return a function that registers a company and gives back its ids and login headers."""

    def _register_and_login(email="ana@acme.test", company_name="Acme"):
        password = "a-long-enough-password"
        body = {"email": email, "password": password, "companyName": company_name, "fullName": "Ana Test"}
        account = client.post("/api/v1/auth/register", json=body).json()
        token = client.post("/api/v1/auth/login", json={"email": email, "password": password}).json()["accessToken"]
        return account, {"Authorization": f"Bearer {token}"}

    return _register_and_login