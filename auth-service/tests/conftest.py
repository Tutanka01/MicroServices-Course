"""Shared test helpers. pytest loads this file automatically."""

import pytest
from fastapi.testclient import TestClient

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