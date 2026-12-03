"""Brief business logic: upload quota (BR6), storage and the analysis request.

Every query takes company_id (BR1).
"""

import math
from datetime import datetime, timedelta

from sqlalchemy import func, select, update
from sqlalchemy.ext.asyncio import AsyncSession

from app.clients.files import FilesClient
from app.core.errors import RateLimitError
from app.db.models import Brief, Campaign, UploadEvent, new_id, utcnow
from app.domain.enums import AnalysisStatus, CampaignStatus
from app.messaging.broker import Broker
from app.services import analysis_service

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


async def save_brief(
    session: AsyncSession,
    files: FilesClient,
    broker: Broker | None,
    *,
    company_id: str,
    campaign_id: str,
    filename: str,
    content_type: str,
    content: bytes,
    publish_timeout_s: float,
) -> Brief:
    """Store the brief in the File Service, request its analysis, then record it.

    Nothing is written before the broker acks the request, so the write lock is never held
    while waiting for RabbitMQ, and a failed request (503) leaves no brief and uses no quota.

    shortcut: if a later step fails, the stored file stays orphaned until the File Service
    retention removes it (30 days); add a compensating delete if that matters. If the commit
    fails after the ack, the worker analyses a brief that does not exist and its result is
    dropped (commit 16).
    """
    stored = await files.store_brief(
        company_id=company_id,
        campaign_id=campaign_id,
        filename=filename,
        content_type=content_type,
        data=content,
    )
    brief = Brief(
        id=new_id("brf"),
        campaign_id=campaign_id,
        company_id=company_id,
        file_id=stored.file_id,
        filename=filename,
        content_type=stored.content_type,
        size_bytes=stored.size_bytes,
        analysis_status=AnalysisStatus.ANALYSING.value,
    )
    await analysis_service.request_analysis(broker, brief, publish_timeout_s)
    session.add(brief)
    record_upload(session, company_id)
    # A new brief replaces the previous one, whatever the analysis state was.
    await session.execute(
        update(Campaign)
        .where(
            Campaign.id == campaign_id,
            Campaign.company_id == company_id,
            Campaign.status.in_(list(CampaignStatus)),
        )
        .values(status=CampaignStatus.BRIEF_UPLOADED.value, updated_at=utcnow())
    )
    await session.commit()
    return brief
