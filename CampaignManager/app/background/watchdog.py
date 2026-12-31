"""Watchdog: fail the work that never answered (Table 12, agreed per attempt).

A DISPATCHED task that a worker started times out when nothing happened since the
campaign.task.started of its current attempt (last_update_at), so a worker that retries
within its budget is never cut off:
- TEXT_GENERATION and PACKAGING: TEXT_TASK_TIMEOUT_S (960 s, 40 s in the demo);
- MEDIA_GENERATION: IMAGE_TASK_TIMEOUT_S (600 s, pending with the media worker).
A task that no worker started yet (last_update_at is still dispatched_at) is waiting in the
queue, which is normal under load: it only times out after QUEUE_TIMEOUT_S (3 h), in case its
message was lost.
shortcut: a retry that waits in the queue again counts in the timeout of the attempt before it,
have the workers announce their retries if long queues and provider failures come together.

A timed-out task becomes FAILED (TASK_TIMEOUT) and its job moves on: it is packaged with the
asset marked failed, and the user can retry it. A result that arrives later is ignored and its
files deleted (task_service).

A brief still ANALYSING after QUEUE_TIMEOUT_S becomes FAILED too, so the user is not left waiting
forever. The start of an analysis is not recorded, so its time in the queue cannot be told apart.

Every change is a conditional UPDATE on the state that was read, so a result that lands at the
same moment wins, and running the watchdog in both replicas is harmless.
"""

import asyncio
from datetime import datetime, timedelta

import structlog
from sqlalchemy import and_, or_, select, update
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from app.config import Settings
from app.core.metrics import TASKS_TIMED_OUT
from app.db.models import Brief, Task, utcnow
from app.domain.enums import AnalysisStatus, TaskStatus, TaskType
from app.services import analysis_service, job_service

TIMEOUT_CODE = "TASK_TIMEOUT"
TIMEOUT_MESSAGE = "The asset took too long to generate."

log = structlog.get_logger()


def task_timeouts(settings: Settings) -> dict[str, int]:
    return {
        TaskType.TEXT_GENERATION.value: settings.text_task_timeout_s,
        TaskType.PACKAGING.value: settings.text_task_timeout_s,
        TaskType.MEDIA_GENERATION.value: settings.image_task_timeout_s,
    }


async def expire(session: AsyncSession, settings: Settings, now: datetime | None = None) -> dict:
    """Fail every timed-out task and analysis in one transaction; return what was failed."""
    now = now or utcnow()
    queue_limit = now - timedelta(seconds=settings.queue_timeout_s)
    tasks: list[str] = []
    for task_type, timeout_s in task_timeouts(settings).items():
        rows = await session.execute(
            select(Task.id, Task.job_id, Task.last_update_at).where(
                Task.task_type == task_type,
                Task.status == TaskStatus.DISPATCHED.value,
                or_(
                    and_(
                        Task.last_update_at.is_distinct_from(Task.dispatched_at),  # started
                        Task.last_update_at <= now - timedelta(seconds=timeout_s),
                    ),
                    and_(
                        Task.last_update_at == Task.dispatched_at,  # still in the queue
                        Task.last_update_at <= queue_limit,
                    ),
                ),
            )
        )
        for task_id, job_id, seen in rows.all():
            result = await session.execute(
                update(Task)
                .where(
                    Task.id == task_id,
                    Task.status == TaskStatus.DISPATCHED.value,
                    Task.last_update_at == seen,  # unchanged since it was read
                )
                .values(status=TaskStatus.FAILED.value, error_code=TIMEOUT_CODE,
                        error_message=TIMEOUT_MESSAGE, finished_at=now, last_update_at=now)
            )  # fmt: skip
            if result.rowcount == 1:
                tasks.append(task_id)
                TASKS_TIMED_OUT.labels(task_type).inc()
                await job_service.advance_job(session, job_id)

    briefs = await session.scalars(
        select(Brief).where(
            Brief.analysis_status == AnalysisStatus.ANALYSING.value,
            Brief.uploaded_at <= queue_limit,
        )
    )
    analyses: list[str] = []
    for brief in briefs.all():
        await analysis_service.fail_timed_out(session, brief)
        analyses.append(brief.id)
        TASKS_TIMED_OUT.labels(analysis_service.TASK_TYPE).inc()

    await session.commit()
    return {"tasks": tasks, "analyses": analyses}


async def watchdog_loop(
    sessionmaker: async_sessionmaker, settings: Settings, stop: asyncio.Event
) -> None:
    """Check every `watchdog_interval_s` until `stop` is set. A failed check is logged and run
    again at the next interval."""
    while True:
        try:
            await asyncio.wait_for(stop.wait(), timeout=settings.watchdog_interval_s)
            return  # stop was set
        except TimeoutError:
            pass
        try:
            async with sessionmaker() as session:
                expired = await expire(session, settings)
            if expired["tasks"] or expired["analyses"]:
                log.warning("watchdog_expired", **expired)
        except Exception:
            log.exception("watchdog_failed")
