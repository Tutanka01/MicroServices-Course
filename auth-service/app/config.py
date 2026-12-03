"""Service settings, read from environment variables."""

import os
from dataclasses import dataclass

# Default values when running locally
DEFAULT_DATABASE_PATH = "data/auth_db.sqlite3"
DEFAULT_BCRYPT_ROUNDS = 12
DEFAULT_JWT_PRIVATE_KEY_PATH = "keys/jwt_private.pem"
DEFAULT_FILE_SERVICE_URL = "http://localhost:8083"


@dataclass(frozen=True)
class Settings:
    """All the configurable values of the service, in one place."""

    database_path: str
    bcrypt_rounds: int
    jwt_private_key_path: str
    file_service_url: str


def load_settings() -> Settings:
    """Read the settings from environment variables, using defaults when missing."""
    return Settings(
        database_path=os.getenv("DATABASE_PATH", DEFAULT_DATABASE_PATH),
        bcrypt_rounds=int(os.getenv("BCRYPT_ROUNDS", DEFAULT_BCRYPT_ROUNDS)),
        jwt_private_key_path=os.getenv("JWT_PRIVATE_KEY_PATH", DEFAULT_JWT_PRIVATE_KEY_PATH),
        file_service_url=os.getenv("FILE_SERVICE_URL", DEFAULT_FILE_SERVICE_URL).rstrip("/"),
    )



def test_file_service_url_drops_the_last_slash(monkeypatch):
    monkeypatch.setenv("FILE_SERVICE_URL", "http://file-service:8080/")

    settings = load_settings()

    assert settings.file_service_url == "http://file-service:8080"