"""Validation and event builders for Media Generation Worker messages."""
from dataclasses import dataclass
from typing import Any
import uuid

COMMON_REQUIRED = (
    "messageId", "messageType", "schemaVersion", "jobId", "taskId",
    "campaignId", "companyId", "attempt", "correlationId",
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
    def run(self):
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
    required = list(COMMON_REQUIRED) + ["run", "channel", "assetKind", "input", "taskType"]
    missing = [key for key in required if key not in payload]
    if missing:
        raise MessageValidationError("Missing required fields: " + ", ".join(missing))
    for key in COMMON_REQUIRED:
        if payload[key] is None or payload[key] == "":
            raise MessageValidationError(f"{key} must not be empty")
    if payload["taskType"] != "MEDIA_GENERATION":
        raise MessageValidationError("taskType must be MEDIA_GENERATION")
    # Assumption from Lalo's statement that the final attempt is attempt 4:
    # attempts are numbered 1, 2, 3, 4 (not 0, 1, 2, 3).
    if not isinstance(payload["attempt"], int) or isinstance(payload["attempt"], bool) or payload["attempt"] < 1:
        raise MessageValidationError("attempt must be a positive integer (starts at 1)")
    if not isinstance(payload["input"], dict):
        raise MessageValidationError("input must be an object")
    channel = str(payload["channel"]).upper()
    if channel not in CHANNELS:
        raise MessageValidationError(f"Unsupported channel: {channel}")
    if str(payload["assetKind"]).upper() != "IMAGE":
        raise MessageValidationError("Only IMAGE assets are supported; VIDEO is out of scope")
    fmt = payload["input"].get("format", "png")
    if not isinstance(fmt, str) or fmt.lower() != "png":
        raise MessageValidationError("Only PNG output is supported")
    prompt = payload["input"].get("prompt")
    if not isinstance(prompt, str) or not prompt.strip():
        raise MessageValidationError("input.prompt must be a non-empty string")
    if not isinstance(payload["run"], (str, int)) or isinstance(payload["run"], bool) or str(payload["run"]) == "":
        raise MessageValidationError("run must be a non-empty string or integer")
    return MediaTask(payload)

def event_base(task: MediaTask, event_type: str) -> dict:
    p = task.raw
    identity = "|".join((str(p["taskId"]), str(p["run"]), str(p["attempt"]), event_type))
    # UUID hex is 32 chars and matches Lalo's allowed messageId pattern.
    return {
        "messageId": uuid.uuid5(EVENT_NAMESPACE, identity).hex,
        "messageType": event_type,
        "schemaVersion": p["schemaVersion"],
        "jobId": p["jobId"],
        "taskId": p["taskId"],
        "campaignId": p["campaignId"],
        "companyId": p["companyId"],
        "attempt": p["attempt"],
        "correlationId": p["correlationId"],
        "run": p["run"],
        "taskType": "MEDIA_GENERATION",
    }

def build_started_event(task: MediaTask) -> dict:
    return event_base(task, "campaign.task.started") | {
        "status": "STARTED", "assetKind": "IMAGE", "channel": task.channel
    }

def build_success_result(task: MediaTask, file_info: dict) -> dict:
    return event_base(task, "campaign.task.succeeded") | {
        "status": "SUCCEEDED",
        "output": {
            "fileId": file_info["fileId"],
            "contentType": file_info["contentType"],
            "sizeBytes": file_info["sizeBytes"],
            "assetKind": "IMAGE",
            "channel": task.channel,
        },
        "error": None,
    }

def build_failure_result(task: MediaTask, code: str, message: str,
                         retryable: bool, retries_exhausted: bool) -> dict:
    return event_base(task, "campaign.task.failed") | {
        "status": "FAILED",
        "output": None,
        "error": {
            "code": code,
            "message": message[:1000],
            "retryable": retryable,
            "retriesExhausted": retries_exhausted,
        },
    }
