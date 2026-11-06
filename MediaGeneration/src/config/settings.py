
from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    """Configuration for the Media Generation Worker."""

    # Application
    app_name: str = "media-generation-worker"
    environment: str = "development"

    # RabbitMQ
    rabbitmq_url: str = "amqp://guest:guest@localhost:5672/"
    media_queue: str = "campaign.media"
    results_queue: str = "campaign.results"

    # File Service
    file_service_url: str = "http://localhost:8080"

    # Media provider
    media_provider: str = "simulated"

    # Worker
    max_retries: int = 3
    retry_delays: list[int] = [10, 60, 300]

    model_config = SettingsConfigDict(
        env_file=".env",
        env_file_encoding="utf-8",
        extra="ignore"
    )


settings = Settings()
