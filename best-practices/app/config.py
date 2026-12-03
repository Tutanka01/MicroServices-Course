"""Service settings, read from environment variables."""

import os
from dataclasses import dataclass

# Default values when running locally
DEFAULT_DATABASE_PATH = "data/knowledge_db.sqlite3"
DEFAULT_JWT_PUBLIC_KEY_PATH = "keys/jwt_public.pem"
DEFAULT_SOURCES_PATH = "config/sources.local.json"
# Demo time scale (architecture document §1.7): real world 1 day / 60 = 1440 s
DEFAULT_POLL_INTERVAL_SECONDS = 1440


@dataclass(frozen=True)
class Settings:
    """All the configurable values of the service, in one place."""

    database_path: str
    jwt_public_key_path: str
    sources_path: str
    poll_interval_seconds: int
    poller_enabled: bool


def load_settings() -> Settings:
    """Read the settings from environment variables, using defaults when missing."""
    return Settings(
        database_path=os.getenv("DATABASE_PATH", DEFAULT_DATABASE_PATH),
        jwt_public_key_path=os.getenv("JWT_PUBLIC_KEY_PATH", DEFAULT_JWT_PUBLIC_KEY_PATH),
        sources_path=os.getenv("SOURCES_PATH", DEFAULT_SOURCES_PATH),
        # At least 1 second, so a wrong value can never make the poller spin without pause
        poll_interval_seconds=max(1, int(os.getenv("POLL_INTERVAL_SECONDS", DEFAULT_POLL_INTERVAL_SECONDS))),
        poller_enabled=os.getenv("POLLER_ENABLED", "true").lower() == "true",
    )
