"""Idempotency-Key for POST /generate (SAD section 3.3): a repeated request never creates
a second job. Keys are scoped to the company and kept for 24 hours.
"""

import hashlib
import json
import re
from datetime import timedelta

from sqlalchemy.ext.asyncio import AsyncSession

from app.core.errors import ConflictError, ValidationFailedError
from app.db.models import IdempotencyKey, utcnow

_VALID_KEY = re.compile(r"[A-Za-z0-9_.:-]{1,128}")  # UUIDs and ULIDs fit


def require_key(key: str | None) -> str:
    if not key:
        raise ValidationFailedError("The Idempotency-Key header is required.")
    if not _VALID_KEY.fullmatch(key):
        raise ValidationFailedError("Invalid Idempotency-Key.")
    return key


def request_hash(campaign_id: str, body: dict) -> str:
    """Same campaign and same normalised body give the same hash."""
    normalised = json.dumps(body, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(f"{campaign_id}\n{normalised}".encode()).hexdigest()


async def replay(
    session: AsyncSession, company_id: str, key: str, req_hash: str, ttl_hours: int
) -> dict | None:
    """Return the stored response of a repeated request, or None for a new key.

    A key reused with a different request is a 409. An expired key is removed (the caller's
    commit makes that final) and treated as new.
    """
    record = await session.get(IdempotencyKey, (company_id, key))
    if record is None:
        return None
    if record.created_at <= utcnow() - timedelta(hours=ttl_hours):
        await session.delete(record)
        await session.flush()  # free the primary key for the new request
        return None
    if record.request_hash != req_hash:
        raise ConflictError("This Idempotency-Key was already used with a different request.")
    return record.response_body


def remember(
    session: AsyncSession, company_id: str, key: str, req_hash: str, job_id: str, response: dict
) -> None:
    """Add the key to the session; the caller commits it together with the job."""
    session.add(
        IdempotencyKey(
            company_id=company_id,
            key=key,
            request_hash=req_hash,
            job_id=job_id,
            response_body=response,
        )
    )
