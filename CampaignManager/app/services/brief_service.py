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
from app.services.generation_service import latest_brief

WINDOW = timedelta(hours=1)
STATUS_OF_BRIEF = {  # campaign status for the analysis state of its latest brief
    AnalysisStatus.PENDING.value: CampaignStatus.BRIEF_UPLOADED,
    AnalysisStatus.ANALYSING.value: CampaignStatus.BRIEF_UPLOADED,
    AnalysisStatus.ANALYSED.value: CampaignStatus.ANALYSED,
    AnalysisStatus.FAILED.value: CampaignStatus.ANALYSIS_FAILED,
}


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


def record_upload(session: AsyncSession, company_id: str) -> UploadEvent:
    """Add the event to the session; the caller commits it together with the brief row."""
    event = UploadEvent(company_id=company_id)
    session.add(event)
    return event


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
    """Store the brief in the File Service, record it, then request its analysis.

    The brief is committed before the request is published, like the tasks in dispatch_service:
    a fast worker answers within milliseconds, and its result is dropped when the brief is not in
    the database yet. It also means the write lock is never held while waiting for RabbitMQ.
    A failed request (503) removes the brief again and uses no quota.

    shortcut: if a later step fails, the stored file stays orphaned until the File Service
    retention removes it (30 days); add a compensating delete if that matters. If the process
    dies before the broker acks, the brief stays ANALYSING until the watchdog fails it.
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
    session.add(brief)
    event = record_upload(session, company_id)
    # A new brief replaces the previous one, whatever the analysis state was.
    await _set_campaign_status(session, brief, CampaignStatus.BRIEF_UPLOADED)
    await session.commit()
    try:
        await analysis_service.request_analysis(broker, brief, publish_timeout_s)
    except Exception:
        await _undo(session, brief, event)
        raise
    return brief


async def _undo(session: AsyncSession, brief: Brief, event: UploadEvent) -> None:
    """Forget a brief whose analysis could not be requested: the campaign follows its previous
    brief again, and the upload does not count in the quota."""
    await session.delete(brief)
    await session.delete(event)
    await session.flush()
    previous = await latest_brief(session, brief.campaign_id, brief.company_id)
    status = (
        CampaignStatus.CREATED if previous is None else STATUS_OF_BRIEF[previous.analysis_status]
    )
    await _set_campaign_status(session, brief, status)
    await session.commit()


async def _set_campaign_status(session: AsyncSession, brief: Brief, status: CampaignStatus) -> None:
    await session.execute(
        update(Campaign)
        .where(Campaign.id == brief.campaign_id, Campaign.company_id == brief.company_id)
        .values(status=status.value, updated_at=utcnow())
    )
