from typing import Any

COMMON_FIELDS = (
    "messageId", "messageType", "schemaVersion", "jobId", "taskId",
    "campaignId", "companyId", "attempt", "correlationId",
)

class MessageValidationError(ValueError):
    pass

def validate_media_task(payload: dict[str, Any]) -> None:
    missing = [field for field in COMMON_FIELDS if field not in payload]
    if missing:
        raise MessageValidationError(f"Missing message envelope fields: {', '.join(missing)}")
    if not isinstance(payload.get("prompt"), str) or not payload["prompt"].strip():
        raise MessageValidationError("Missing or empty 'prompt'.")
    if str(payload.get("mediaType", "")).upper() not in {"IMAGE", "VIDEO"}:
        raise MessageValidationError("mediaType must be IMAGE or VIDEO.")
    if "run" not in payload:
        raise MessageValidationError(
            "Missing 'run'. The File Service idempotency key requires taskId and run; "
            "confirm this field with the message producer."
        )
