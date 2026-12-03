"""Environment-driven configuration for the Media Generation Worker."""
from dataclasses import dataclass
import os
from dotenv import load_dotenv

load_dotenv()

def _int(name, default):
    return int(os.getenv(name, str(default)))

def _float(name, default):
    return float(os.getenv(name, str(default)))

@dataclass(frozen=True)
class Settings:
    rabbitmq_url: str = os.getenv("RABBITMQ_URL", "amqp://media-worker:CHANGE_ME@localhost:5672/%2F")
    task_queue: str = os.getenv("MEDIA_TASK_QUEUE", "campaign.media")
    results_exchange: str = os.getenv("RESULTS_EXCHANGE", "campaign.results")
    # campaign.results is a fanout exchange: the agreed routing key is empty.
    results_routing_key: str = ""
    retry_exchange: str = os.getenv("RETRY_EXCHANGE", "campaign.retry")
    retry_routing_key: str = os.getenv("RETRY_ROUTING_KEY", "campaign.media")
    retry_delays: tuple = ("10s", "60s", "300s")
    file_service_base_url: str = os.getenv("FILE_SERVICE_BASE_URL", "http://localhost:8000").rstrip("/")
    file_service_upload_path: str = os.getenv("FILE_SERVICE_UPLOAD_PATH", "/internal/v1/files")
    file_service_token: str = os.getenv("FILE_SERVICE_TOKEN", "")
    file_service_timeout: float = _float("FILE_SERVICE_TIMEOUT_SECONDS", 30)
    max_file_size: int = _int("FILE_SERVICE_MAX_SIZE_BYTES", 100 * 1024 * 1024)
    task_id_param: str = os.getenv("FILE_SERVICE_TASK_ID_PARAM", "taskId")
    run_param: str = os.getenv("FILE_SERVICE_RUN_PARAM", "run")
    # Lalo specifies four total attempts: initial attempt 1 + three retries.
    max_attempt: int = _int("MAX_ATTEMPT", 4)
    image_watchdog_seconds: float = _float("IMAGE_TASK_TIMEOUT_S", 600)
    provider_timeout_seconds: float = _float("IMAGE_PROVIDER_TIMEOUT_S", 120)
    demo_provider_timeout_seconds: float = _float("DEMO_IMAGE_PROVIDER_TIMEOUT_S", 5)
    demo_file_service_timeout_seconds: float = _float("DEMO_FILE_SERVICE_TIMEOUT_S", 10)
    mode: str = os.getenv("WORKER_MODE", "demo").lower()
    provider_mode: str = os.getenv("PROVIDER_MODE", "simulated").lower()
    image_width: int = _int("SIMULATED_IMAGE_WIDTH", 1024)
    image_height: int = _int("SIMULATED_IMAGE_HEIGHT", 1024)

    @property
    def active_file_timeout(self):
        value = self.demo_file_service_timeout_seconds if self.mode == "demo" else self.file_service_timeout
        if value <= 0 or value >= self.image_watchdog_seconds:
            raise ValueError("Active File Service timeout must be positive and shorter than IMAGE_TASK_TIMEOUT_S")
        return value

    @property
    def active_provider_timeout(self):
        value = self.demo_provider_timeout_seconds if self.mode == "demo" else self.provider_timeout_seconds
        budget = self.image_watchdog_seconds - self.active_file_timeout
        if value <= 0 or budget <= 0:
            raise ValueError("Provider/File Service timeout budgets must fit inside IMAGE_TASK_TIMEOUT_S")
        return min(value, budget)

settings = Settings()
