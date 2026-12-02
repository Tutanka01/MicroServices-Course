"""Service settings, read from environment variables."""

import os
from dataclasses import dataclass

# Default location of the SQLite database file (knowledge_db) when running locally
DEFAULT_DATABASE_PATH = "data/knowledge_db.sqlite3"


@dataclass(frozen=True)
class Settings:
    """All the configurable values of the service, in one place."""

    database_path: str


def load_settings() -> Settings:
    """Read the settings from environment variables, using defaults when missing."""
    return Settings(
        database_path=os.getenv("DATABASE_PATH", DEFAULT_DATABASE_PATH),
    )