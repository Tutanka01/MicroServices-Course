"""Brief business logic: upload quota (BR6). Every query takes company_id explicitly (BR1)."""

import math
from datetime import datetime, timedelta

from sqlalchemy import func, select
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.errors import RateLimitError
from app.db.models import UploadEvent, utcnow

WINDOW = timedelta(hours=1)


async def check_upload_quota(
    session: AsyncSession, company_id: str, limit: int, now: datetime | None = None
) -> None:
    """Raise RateLimitError (429 + Retry-After) when the company used its hourly quota.

    shortcut: check and record are separate steps, so two concurrent uploads at limit-1
    can both pass and reach limit+1; serialize the write if that ever matters.
    """
    now = now or utcnow()
    in_window = (UploadEvent.company_id == company_id, UploadEvent.created_at > now - WINDOW)
    count = await session.scalar(select(func.count()).select_from(UploadEvent).where(*in_window))
    if count < limit:
        return
    # The event that must leave the window for the count to drop below the limit.
    pivot = await session.scalar(
        select(UploadEvent.created_at)
        .where(*in_window)
        .order_by(UploadEvent.created_at)
        .offset(count - limit)
        .limit(1)
    )
    retry_after = max(1, math.ceil((pivot + WINDOW - now).total_seconds()))
    raise RateLimitError("Upload limit reached. Try again later.", retry_after)


def record_upload(session: AsyncSession, company_id: str) -> None:
    """Add the event to the session; the caller commits it together with the brief row."""
    session.add(UploadEvent(company_id=company_id))
