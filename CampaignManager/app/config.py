"""Service configuration loaded from environment variables."""

from functools import lru_cache
from pathlib import Path
from typing import Literal

from pydantic import Field, field_validator
from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    """Campaign Manager settings.

    Values are read from environment variables or from a local .env file.
    Defaults follow the Software Architecture Document (Tables 11-13, BR2, BR6).
    Secrets have no default value and must never be committed.
    """

    model_config = SettingsConfigDict(
        env_file=".env",
        env_file_encoding="utf-8",
        extra="ignore",
    )

    # Service
    service_name: str = "campaign-manager"
    environment: str = "development"
    log_level: Literal["DEBUG", "INFO", "WARNING", "ERROR", "CRITICAL"] = "INFO"

    # Storage (ADR-03: one SQLite file per service, WAL mode)
    database_url: str = "sqlite+aiosqlite:///./data/campaign.db"

    # Messaging (credentials are provided through the URL in .env). An empty URL turns
    # messaging off: the API still starts, which is only meant for tests and local work.
    rabbitmq_url: str = "amqp://localhost:5672/"
    rabbitmq_connect_timeout_s: float = Field(default=5.0, gt=0)
    rabbitmq_reconnect_interval_s: float = Field(default=2.0, gt=0)
    rabbitmq_publish_timeout_s: float = Field(default=5.0, gt=0)  # wait for the broker ack
    rabbitmq_prefetch_count: int = Field(default=10, ge=1)  # unacked results per replica

    # Internal services (Docker Compose DNS names, port 8080)
    auth_base_url: str = "http://auth-company:8080"
    files_base_url: str = "http://file-service:8080"
    guidelines_base_url: str = "http://best-practices:8080"

    # JWT validation (ADR-05)
    jwt_public_key: str | None = None
    jwt_public_key_path: Path | None = None

    # Timeouts (Table 13)
    http_connect_timeout_s: float = 2.0
    http_read_timeout_s: float = 5.0
    upload_read_timeout_s: float = 20.0
    sqlite_busy_timeout_ms: int = 5000

    # Business limits (BR2, BR6, section 3.3)
    max_brief_size_bytes: int = 20 * 1024 * 1024
    max_uploads_per_hour: int = 60
    max_running_jobs_per_company: int = 5
    max_queued_jobs_per_company: int = 100

    # Dispatcher: how often queued jobs are started and pending tasks published
    dispatch_interval_s: float = Field(default=1.0, gt=0)
    dispatch_batch_size: int = Field(default=100, ge=1)
    idempotency_key_ttl_hours: int = 24

    # Periodic cleanup of campaign_db (idempotency keys, upload events, processed messages)
    maintenance_interval_s: int = Field(default=3600, ge=1)
    processed_message_ttl_days: int = Field(default=7, ge=1)

    # Watchdog, per attempt, counted from the moment a worker starts it (agreed with the workers;
    # Table 12 said 300 s from the first send).
    # Text covers the generation worker's retries and breaker postponements (780 s worst case).
    # Demo: TEXT_TASK_TIMEOUT_S=40, only with message-broker/definitions.demo.json (TTL / 60).
    watchdog_interval_s: int = Field(default=60, ge=1)
    text_task_timeout_s: int = Field(default=960, ge=1)  # also packaging
    image_task_timeout_s: int = Field(default=600, ge=1)  # pending with the media worker
    # Longest wait in a queue before a task or an analysis counts as lost. Keep it above the
    # longest queue you expect (400 texts of 60 s with 3 workers: 2 h 15).
    queue_timeout_s: int = Field(default=10800, ge=1)

    @field_validator("log_level", mode="before")
    @classmethod
    def _upper_log_level(cls, value: object) -> object:
        return value.upper() if isinstance(value, str) else value


@lru_cache
def get_settings() -> Settings:
    """Return the settings, loaded once per process."""
    return Settings()
