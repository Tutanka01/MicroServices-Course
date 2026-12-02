"""Tests for the settings loaded from environment variables."""

from app.config import DEFAULT_DATABASE_PATH, load_settings


def test_uses_default_database_path_when_variable_is_missing(monkeypatch):
    monkeypatch.delenv("DATABASE_PATH", raising=False)

    settings = load_settings()

    assert settings.database_path == DEFAULT_DATABASE_PATH


def test_reads_database_path_from_environment(monkeypatch):
    monkeypatch.setenv("DATABASE_PATH", "/data/test.sqlite3")

    settings = load_settings()

    assert settings.database_path == "/data/test.sqlite3"