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




def test_reads_private_key_path_from_environment(monkeypatch):
    monkeypatch.setenv("JWT_PRIVATE_KEY_PATH", "/run/secrets/jwt_private.pem")

    settings = load_settings()

    assert settings.jwt_private_key_path == "/run/secrets/jwt_private.pem"



def test_file_service_url_drops_the_last_slash(monkeypatch):
    monkeypatch.setenv("FILE_SERVICE_URL", "http://file-service:8080/")

    settings = load_settings()

    assert settings.file_service_url == "http://file-service:8080"