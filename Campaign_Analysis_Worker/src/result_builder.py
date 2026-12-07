"""
Builders for `campaign.task.*` events aligned with the shared Campaign Manager contracts.

- Deterministic `messageId` derived from `(taskId, run, attempt, messageType)`.
- `occurredAt` formatted as ISO 8601 UTC with milliseconds (`YYYY-MM-DDTHH:MM:SS.mmmZ`).
- `output.summary` structured 1:1 with `generation-worker`'s `input.analysis` schema
  (`summary` and `keyMessages` required, plus optional analysis fields).
"""

from __future__ import annotations

import hashlib
from datetime import datetime, timezone
from typing import Any

SCHEMA_VERSION = "1.1"
MAX_STRING_LENGTH = 500
MAX_LIST_ITEMS = 8


def build_deterministic_message_id(
    task_id: str | None,
    run: int,
    attempt: int,
    message_type: str,
) -> str:
    """Return a deterministic ID matching `^[A-Za-z0-9_-]{1,64}$` for deduplication."""
    raw = f"{task_id or 'unknown'}:{run}:{attempt}:{message_type}"
    digest = hashlib.sha256(raw.encode("utf-8")).hexdigest()[:32]
    return f"msg_{digest}"


def format_occurred_at(dt: datetime | None = None) -> str:
    """Format a UTC timestamp as ISO 8601 with milliseconds (`YYYY-MM-DDTHH:MM:SS.mmmZ`)."""
    now = (dt or datetime.now(timezone.utc)).astimezone(timezone.utc)
    return now.strftime("%Y-%m-%dT%H:%M:%S.") + f"{now.microsecond // 1000:03d}Z"


def _truncate_text(value: Any, max_length: int = MAX_STRING_LENGTH) -> str | None:
    """Convert a scalar value to a trimmed string bounded to `max_length`."""
    if value is None:
        return None
    text = str(value).strip()
    if not text:
        return None
    if len(text) <= max_length:
        return text
    return f"{text[: max_length - 3].rstrip()}..."


def _compact_list(value: Any, max_items: int = MAX_LIST_ITEMS) -> list[str]:
    """Normalize a list-like field into a bounded list of non-empty strings."""
    if isinstance(value, str):
        text = _truncate_text(value, max_length=240)
        return [text] if text else []
    if not isinstance(value, list):
        return []
    items: list[str] = []
    for entry in value[:max_items]:
        text = _truncate_text(entry, max_length=240)
        if text:
            items.append(text)
    return items


def build_structured_summary(analysis_result: dict[str, Any]) -> dict[str, Any]:
    """Normalize LLM analysis output into the `output.summary` / `input.analysis` contract."""
    # Support nested `summary` object if the LLM already returned the wrapped structure
    source: dict[str, Any] = (
        analysis_result["summary"]
        if isinstance(analysis_result.get("summary"), dict)
        else analysis_result
    )

    structured: dict[str, Any] = {}

    scalar_aliases: dict[str, tuple[str, ...]] = {
        "sourceLanguage": ("sourceLanguage", "source_language", "language"),
        "summary": ("summary", "overview", "headline", "coreMessage", "objective"),
        "targetAudience": ("targetAudience", "target_audience", "audience"),
        "tone": ("tone", "brandVoice", "voice"),
        "callToAction": ("callToAction", "call_to_action", "cta"),
    }
    for target_key, aliases in scalar_aliases.items():
        for alias in aliases:
            if alias in source:
                val = _truncate_text(source[alias])
                if val is not None:
                    structured[target_key] = val
                    break

    list_aliases: dict[str, tuple[str, ...]] = {
        "objectives": ("objectives", "goals", "campaignObjectives"),
        "keyMessages": ("keyMessages", "key_messages", "messages", "highlights"),
        "productFacts": ("productFacts", "product_facts", "facts", "features"),
    }
    for target_key, aliases in list_aliases.items():
        for alias in aliases:
            if alias in source:
                items = _compact_list(source[alias])
                if items:
                    structured[target_key] = items
                    break

    # Guarantee required fields (`summary` and `keyMessages`) are always valid non-empty values
    if "summary" not in structured:
        fallback_text = next(
            (
                _truncate_text(v)
                for v in source.values()
                if isinstance(v, (str, int, float, bool)) and _truncate_text(v)
            ),
            None,
        )
        structured["summary"] = fallback_text or "Campaign brief analysis completed."

    if not structured.get("keyMessages"):
        structured["keyMessages"] = [structured["summary"]]

    return structured


def _base_envelope(
    payload: dict[str, Any],
    message_type: str,
    run: int,
    attempt: int,
    occurred_at: str | None = None,
) -> dict[str, Any]:
    task_id = payload.get("taskId")
    return {
        "messageId": build_deterministic_message_id(task_id, run, attempt, message_type),
        "messageType": message_type,
        "schemaVersion": SCHEMA_VERSION,
        "jobId": payload.get("jobId"),
        "taskId": task_id,
        "campaignId": payload.get("campaignId"),
        "companyId": payload.get("companyId"),
        "taskType": "BRIEF_ANALYSIS",
        "run": run,
        "attempt": attempt,
        "correlationId": payload.get("correlationId"),
        "occurredAt": occurred_at or format_occurred_at(),
    }


def build_task_started_event(
    payload: dict[str, Any],
    run: int,
    attempt: int,
    occurred_at: str | None = None,
) -> dict[str, Any]:
    """Construct `campaign.task.started` for `campaign.results`."""
    return _base_envelope(
        payload=payload,
        message_type="campaign.task.started",
        run=run,
        attempt=attempt,
        occurred_at=occurred_at,
    )


def build_task_succeeded_event(
    payload: dict[str, Any],
    attempt: int,
    run_id: int | None,
    analysis_result: dict[str, Any],
    occurred_at: str | None = None,
) -> dict[str, Any]:
    """Construct `campaign.task.succeeded` with `output.summary` and `error: null`."""
    run = int(run_id) if run_id is not None else 1
    event = _base_envelope(
        payload=payload,
        message_type="campaign.task.succeeded",
        run=run,
        attempt=attempt,
        occurred_at=occurred_at,
    )
    event["output"] = {
        "summary": build_structured_summary(analysis_result),
    }
    event["error"] = None
    return event


def build_task_failed_event(
    payload: dict[str, Any],
    run: int,
    attempt: int,
    error_code: str,
    error_message: str,
    retryable: bool,
    retries_exhausted: bool,
    occurred_at: str | None = None,
) -> dict[str, Any]:
    """Construct terminal `campaign.task.failed` event matching the shared schema."""
    event = _base_envelope(
        payload=payload,
        message_type="campaign.task.failed",
        run=run,
        attempt=attempt,
        occurred_at=occurred_at,
    )
    event["assets"] = []
    event["error"] = {
        "code": error_code,
        "message": error_message,
        "retryable": retryable,
        "retriesExhausted": retries_exhausted,
    }
    return event
