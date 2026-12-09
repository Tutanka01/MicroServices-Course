"""
Shared RabbitMQ topology constants for the Campaign Analysis Worker (Agreement CM-D1).

All workers perform passive declares against pre-provisioned exchanges and queues defined in
message-broker/definitions.json (or message-broker/definitions.demo.json for demo mode).
"""
from __future__ import annotations

from typing import Final

# Primary work and result queues/exchanges
ANALYSIS_QUEUE: Final[str] = "campaign.analysis"
GENERATION_QUEUE: Final[str] = "campaign.generation"
MEDIA_QUEUE: Final[str] = "campaign.media"
PACKAGE_QUEUE: Final[str] = "campaign.package"
RESULTS_EXCHANGE: Final[str] = "campaign.results"
RESULTS_QUEUE: Final[str] = "campaign.results"
DEAD_LETTER_QUEUE: Final[str] = "campaign.dead-letter"

# Retry headers exchange and retry queues
RETRY_EXCHANGE: Final[str] = "campaign.retry"
RETRY_HEADER_NAME: Final[str] = "retry-delay"

RETRY_DELAYS: Final[tuple[str, ...]] = ("10s", "60s", "300s")
MAX_RETRY_ATTEMPTS: Final[int] = len(RETRY_DELAYS)

RETRY_QUEUES: Final[dict[str, str]] = {
    "10s": "campaign.retry.10s",
    "60s": "campaign.retry.60s",
    "300s": "campaign.retry.300s",
}

# Standard queue arguments (for reference / local test validation)
STANDARD_QUEUE_ARGUMENTS: Final[dict[str, object]] = {
    "x-max-length": 10000,
    "x-overflow": "reject-publish",
    "x-dead-letter-exchange": "",
    "x-dead-letter-routing-key": DEAD_LETTER_QUEUE,
}


def get_retry_delay_for_attempt(attempt: int) -> str | None:
    """Return the retry-delay header value for a failed attempt (1-based), or None if exhausted."""
    index = attempt - 1
    if 0 <= index < len(RETRY_DELAYS):
        return RETRY_DELAYS[index]
    return None
