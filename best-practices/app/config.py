"""Service settings, read from environment variables."""

import os
from dataclasses import dataclass

# Default values when running locally
DEFAULT_DATABASE_PATH = "data/knowledge_db.sqlite3"
DEFAULT_JWT_PUBLIC_KEY_PATH = "keys/jwt_public.pem"


@dataclass(frozen=True)
class Settings:
    """All the configurable values of the service, in one place."""

    database_path: str
    jwt_public_key_path: str


def load_settings() -> Settings:
    """Read the settings from environment variables, using defaults when missing."""
    return Settings(
        database_path=os.getenv("DATABASE_PATH", DEFAULT_DATABASE_PATH),
        jwt_public_key_path=os.getenv("JWT_PUBLIC_KEY_PATH", DEFAULT_JWT_PUBLIC_KEY_PATH),
    )