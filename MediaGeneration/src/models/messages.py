
"""Validation and event builders for Media Generation Worker messages."""

from dataclasses import dataclass
from datetime import datetime, timezone
from typing import Any
import uuid


COMMON_REQUIRED = (
    "messageId",
    "messageType",
    "schemaVersion",
    "jobId",
    "taskId",
    "campaignId",
    "companyId",
    "attempt",
    "correlationId",
)

CHANNELS = {"LINKEDIN", "INSTAGRAM", "TIKTOK", "WEB"}
EVENT_NAMESPACE = uuid.UUID("c5c62a70-89ef-4bb5-bb8b-69e34a61cbe7")


class MessageValidationError(ValueError):
    pass


@dataclass(frozen=True)
class MediaTask:
    raw: dict[str, Any]

    @property
    def task_id(self):
        return str(self.raw["taskId"])

    @property
    def campaign_id(self):
        return str(self.raw["campaignId"])

    @property
    def company_id(self):
        return str(self.raw["companyId"])

    @property
    def run(self):
        # File Service query parameter: send the run as text.
        return str(self.raw["run"])

    @property
    def channel(self):
        return str(self.raw["channel"]).upper()

    @property
    def attempt(self):
        return int(self.raw["attempt"])


def validate_media_task(payload: Any) -> MediaTask:
    if not isinstance(payload, dict):
        raise MessageValidationError("Message body must be a JSON object")

    required = list(COMMON_REQUIRED) + [
        "run",
        "channel",
        "assetKind",
        "input",
        "taskType",
    ]

    missing = [key for key in required if key not in payload]
    if missing:
        raise MessageValidationError(
            "Missing required fields: " + ", ".join(missing)
        )

    for key in COMMON_REQUIRED:
        if payload[key] is None or payload[key] == "":
            raise MessageValidationError(f"{key} must not be empty")

    if payload["taskType"] != "MEDIA_GENERATION":
        raise MessageValidationError("taskType must be MEDIA_GENERATION")

    if (
        not isinstance(payload["attempt"], int)
        or isinstance(payload["attempt"], bool)
        or not 1 <= payload["attempt"] <= 4
    ):
        raise MessageValidationError("attempt must be an integer between 1 and 4")

    if not isinstance(payload["run"], int) or isinstance(payload["run"], bool):
        raise MessageValidationError("run must be a positive integer")

    if payload["run"] < 1:
        raise MessageValidationError("run must be a positive integer")

    if not isinstance(payload["input"], dict):
        raise MessageValidationError("input must be an object")

    channel = str(payload["channel"]).upper()
    if channel not in CHANNELS:
        raise MessageValidationError(f"Unsupported channel: {channel}")

    if str(payload["assetKind"]).upper() != "IMAGE":
        raise MessageValidationError(
            "Only IMAGE assets are supported; VIDEO is out of scope"
        )

    fmt = payload["input"].get("format", "png")
    if not isinstance(fmt, str) or fmt.lower() != "png":
        raise MessageValidationError("Only PNG output is supported")

    prompt = payload["input"].get("prompt")
    if not isinstance(prompt, str) or not prompt.strip():
        raise MessageValidationError("input.prompt must be a non-empty string")

    return MediaTask(payload)


def _utc_timestamp() -> str:
    """Return an ISO 8601 UTC timestamp with millisecond precision."""
    return (
        datetime.now(timezone.utc)
        .isoformat(timespec="milliseconds")
        .replace("+00:00", "Z")
    )


def event_base(task: MediaTask, event_type: str) -> dict:
    p = task.raw

    identity = "|".join(
        (
            str(p["taskId"]),
            str(p["run"]),
            str(p["attempt"]),
            event_type,
        )
    )

    return {
        "messageId": uuid.uuid5(EVENT_NAMESPACE, identity).hex,
        "messageType": event_type,
        "schemaVersion": p["schemaVersion"],
        "jobId": p["jobId"],
        "taskId": p["taskId"],
        "campaignId": p["campaignId"],
        "companyId": p["companyId"],
        "taskType": "MEDIA_GENERATION",
        "run": p["run"],
        "attempt": p["attempt"],
        "correlationId": p["correlationId"],
        "occurredAt": _utc_timestamp(),
    }


def build_started_event(task: MediaTask) -> dict:
    return event_base(task, "campaign.task.started")


def build_success_result(task: MediaTask, file_info: dict) -> dict:
    return event_base(task, "campaign.task.succeeded") | {
        "assets": [
            {
                "fileId": file_info["fileId"],
                "kind": "IMAGE",
                "contentType": file_info["contentType"],
                "sizeBytes": file_info["sizeBytes"],
            }
        ],
        "error": None,
    }


def build_failure_result(
    task: MediaTask,
    code: str,
    message: str,
    retryable: bool,
    retries_exhausted: bool,
) -> dict:
    return event_base(task, "campaign.task.failed") | {
        "assets": [],
        "error": {
            "code": code,
            "message": message[:1000],
            "retryable": retryable,
            "retriesExhausted": retries_exhausted,
        },
    }
