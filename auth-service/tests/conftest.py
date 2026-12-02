"""Shared test helpers. pytest loads this file automatically."""

import pytest
from fastapi.testclient import TestClient

from app.main import app


@pytest.fixture
def database_path(tmp_path):
    """Path of a temporary database, different for every test."""
    return str(tmp_path / "test.sqlite3")


@pytest.fixture
def client(database_path, monkeypatch):
    """A test client with its own temporary database."""
    monkeypatch.setenv("DATABASE_PATH", database_path)
    # 4 rounds = fast hashing for tests only (the service uses 12)
    monkeypatch.setenv("BCRYPT_ROUNDS", "4")
    with TestClient(app) as test_client:
        yield test_client