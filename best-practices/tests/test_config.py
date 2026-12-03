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

def test_poller_defaults(monkeypatch):
    for name in ("SOURCES_PATH", "POLL_INTERVAL_SECONDS", "POLLER_ENABLED"):
        monkeypatch.delenv(name, raising=False)

    settings = load_settings()

    assert settings.sources_path == "config/sources.local.json"
    assert settings.poll_interval_seconds == 1440
    assert settings.poller_enabled is True


def test_poller_settings_from_environment(monkeypatch):
    monkeypatch.setenv("SOURCES_PATH", "/app/config/sources.json")
    monkeypatch.setenv("POLL_INTERVAL_SECONDS", "0")  # too small: raised to 1 second
    monkeypatch.setenv("POLLER_ENABLED", "false")

    settings = load_settings()

    assert settings.sources_path == "/app/config/sources.json"
    assert settings.poll_interval_seconds == 1
    assert settings.poller_enabled is False
