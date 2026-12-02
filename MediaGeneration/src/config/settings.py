import os
from dataclasses import dataclass
from dotenv import load_dotenv

load_dotenv()

@dataclass(frozen=True)
class Settings:
    app_name: str = os.getenv("APP_NAME", "media-generation-worker")
    environment: str = os.getenv("ENVIRONMENT", "development")
    rabbitmq_url: str = os.getenv("RABBITMQ_URL", "amqp://guest:guest@localhost:5672/")
    media_queue: str = os.getenv("MEDIA_QUEUE", "campaign.media")
    results_exchange: str = os.getenv("RESULTS_EXCHANGE", "campaign.results")
    results_routing_key: str = os.getenv("RESULTS_ROUTING_KEY", "campaign.results")
    results_exchange_type: str = os.getenv("RESULTS_EXCHANGE_TYPE", "direct")
    file_service_url: str = os.getenv("FILE_SERVICE_URL", "http://localhost:8080").rstrip("/")
    file_service_upload_path: str = os.getenv("FILE_SERVICE_UPLOAD_PATH", "/internal/v1/files")
    file_service_token: str = os.getenv("FILE_SERVICE_TOKEN", "")
    file_service_timeout_seconds: int = int(os.getenv("FILE_SERVICE_TIMEOUT_SECONDS", "120"))
    media_provider: str = os.getenv("MEDIA_PROVIDER", "simulated")
    max_file_size_bytes: int = int(os.getenv("MAX_FILE_SIZE_BYTES", str(100 * 1024 * 1024)))

settings = Settings()
