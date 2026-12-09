"""Periodic cleanup so campaign_db does not grow without limit.

Removes idempotency keys past their TTL (section 3.3), upload events outside the quota window
(BR6) and processed message ids older than the redelivery horizon. Files are deleted by the
File Service itself (retention, BR8), never here. Every DELETE is idempotent, so running the
loop in both replicas is harmless.
"""

import asyncio
from datetime import datetime, timedelta

import structlog
from sqlalchemy import delete
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from app.config import Settings
from app.db.models import IdempotencyKey, ProcessedMessage, UploadEvent, utcnow
from app.services.brief_service import WINDOW as UPLOAD_WINDOW

log = structlog.get_logger()


async def purge_expired(
    session: AsyncSession, settings: Settings, now: datetime | None = None
) -> dict[str, int]:
    """Delete expired rows in one transaction; return the number removed per table."""
    now = now or utcnow()
    statements = {
        "idempotency_keys": delete(IdempotencyKey).where(
            IdempotencyKey.created_at <= now - timedelta(hours=settings.idempotency_key_ttl_hours)
        ),
        "upload_events": delete(UploadEvent).where(UploadEvent.created_at <= now - UPLOAD_WINDOW),
        "processed_messages": delete(ProcessedMessage).where(
            ProcessedMessage.processed_at
            <= now - timedelta(days=settings.processed_message_ttl_days)
        ),
    }
    removed = {}
    for table, statement in statements.items():
        result = await session.execute(statement)
        removed[table] = result.rowcount or 0
    await session.commit()
    return removed


async def maintenance_loop(
    sessionmaker: async_sessionmaker, settings: Settings, stop: asyncio.Event
) -> None:
    """Wait one interval, purge, repeat until `stop` is set. A failed run is logged and retried
    at the next interval: cleanup must never bring the service down.
    """
    while True:
        try:
            await asyncio.wait_for(stop.wait(), timeout=settings.maintenance_interval_s)
            return  # stop was set
        except TimeoutError:
            pass
        try:
            async with sessionmaker() as session:
                removed = await purge_expired(session, settings)
            log.info("maintenance_done", **removed)
        except Exception:
            log.exception("maintenance_failed")
