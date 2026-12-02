"""
Builders for compact task summary payloads and `campaign.task.succeeded` events.

Keeps RabbitMQ result messages lightweight while referencing the full analysis JSON
persisted in the File Service via `output.analysisFileId`.
"""

from __future__ import annotations

import uuid
from datetime import datetime, timezone
from typing import Any

MAX_STRING_LENGTH = 240
MAX_LIST_ITEMS = 5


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
    """Normalize a list-like field into a bounded list of concise strings."""
    if not isinstance(value, list):
        return []
    items: list[str] = []
    for entry in value[:max_items]:
        text = _truncate_text(entry, max_length=120)
        if text:
            items.append(text)
    return items


def build_compact_summary(analysis_result: dict[str, Any]) -> dict[str, Any]:
    """Extract a concise summary from the full LLM brief analysis response."""
    summary: dict[str, Any] = {}

    field_aliases: dict[str, tuple[str, ...]] = {
        "objective": ("objective", "campaignObjective", "goal"),
        "targetAudience": ("targetAudience", "target_audience", "audience"),
        "tone": ("tone", "brandVoice", "voice"),
        "headline": ("headline", "coreMessage", "summary"),
    }

    for target_key, aliases in field_aliases.items():
        for alias in aliases:
            if alias in analysis_result:
                compact_value = _truncate_text(analysis_result[alias])
                if compact_value is not None:
                    summary[target_key] = compact_value
                    break

    list_aliases: dict[str, tuple[str, ...]] = {
        "keyMessages": ("keyMessages", "key_messages", "messages", "highlights"),
        "channels": ("channels", "recommendedChannels", "recommended_channels"),
    }

    for target_key, aliases in list_aliases.items():
        for alias in aliases:
            if alias in analysis_result:
                compact_items = _compact_list(analysis_result[alias])
                if compact_items:
                    summary[target_key] = compact_items
                    break

    # Fallback: if the LLM used an unexpected schema, keep up to 4 compact scalar previews
    if not summary:
        for key, value in list(analysis_result.items())[:4]:
            if isinstance(value, (str, int, float, bool)):
                compact_value = _truncate_text(value)
                if compact_value is not None:
                    summary[key] = compact_value

    return summary


def build_task_succeeded_event(
    payload: dict[str, Any],
    attempt: int,
    run_id: str | None,
    analysis_file_id: str,
    analysis_result: dict[str, Any],
) -> dict[str, Any]:
    """Construct the `campaign.task.succeeded` event for `campaign.results`."""
    event: dict[str, Any] = {
        "messageId": f"msg_{uuid.uuid4().hex}",
        "messageType": "campaign.task.succeeded",
        "jobId": payload.get("jobId"),
        "taskId": payload.get("taskId"),
        "taskType": "BRIEF_ANALYSIS",
        "status": "SUCCEEDED",
        "attempt": attempt,
        "correlationId": payload.get("correlationId"),
        "output": {
            "analysisFileId": analysis_file_id,
            "summary": build_compact_summary(analysis_result),
        },
        "timestamp": datetime.now(timezone.utc).isoformat(),
    }

    # Agreement D3: echo `run` when supplied by Campaign Manager
    if run_id is not None:
        event["run"] = run_id

    return event