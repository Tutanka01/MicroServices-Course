"""Retry the failed assets of a finished job (FR10).

Only a finished job with something left to do can be retried:
- PARTIALLY_SUCCEEDED or FAILED with failed assets: those assets run again;
- FAILED because packaging failed (every asset final): packaging runs again.
A retried task keeps its taskId, adds 1 to run and starts again from attempt 1, so a late
result of the old run is ignored (and its files compensated). The job keeps the brand profile,
guideline versions and analysis it pinned at creation (BR5), and goes back to QUEUED: it
waits for a free slot like any other job.
"""

from sqlalchemy import select, update
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.errors import ConflictError, NotFoundError
from app.core.metrics import ASSETS_RETRIED
from app.db.models import Job
from app.domain.enums import JobStatus, TaskStatus
from app.services import job_service
from app.services.generation_service import check_queue_capacity

RETRYABLE_JOBS = (JobStatus.PARTIALLY_SUCCEEDED.value, JobStatus.FAILED.value)


async def retry_job(
    session: AsyncSession,
    *,
    campaign_id: str,
    company_id: str,
    job_id: str | None,
    task_ids: list[str] | None,
    max_queued_jobs: int,
) -> Job:
    """Reset the failed assets (all, or the given ones) and queue the job again.

    Nothing is committed here. The first write is a conditional UPDATE of the job, so of two
    concurrent retries (a double click) the second one gets 409 instead of a database error.
    """
    job = await _job_to_retry(session, campaign_id, company_id, job_id)
    job_id = job.id
    await check_queue_capacity(session, company_id, max_queued_jobs)
    await session.rollback()  # end the read snapshot: the claim below starts the write

    claimed = await session.execute(
        update(Job)
        .where(Job.id == job_id, Job.status.in_(RETRYABLE_JOBS))
        .values(status=JobStatus.QUEUED.value, started_at=None, finished_at=None)
    )
    if claimed.rowcount != 1:
        raise ConflictError("This job is already being retried.")
    job = await session.get(Job, job_id, populate_existing=True)
    assets, packaging = await job_service.job_tasks(session, job_id)
    failed = {task.id: task for task in assets if task.status == TaskStatus.FAILED.value}

    if task_ids:
        not_retryable = sorted(set(task_ids) - failed.keys())
        if not_retryable:
            raise ConflictError(f"Only failed assets can be retried: {', '.join(not_retryable)}.")
        selected = [failed[task_id] for task_id in dict.fromkeys(task_ids)]
    else:
        selected = list(failed.values())
    packaging_failed = packaging is not None and packaging.status == TaskStatus.FAILED.value
    if not selected and not packaging_failed:
        raise ConflictError("This job has nothing to retry.")

    for task in selected:
        task.run += 1
        task.status = TaskStatus.PENDING.value
        task.attempt = 0
        task.output_file_ids = task.error_code = task.error_message = None
        task.dispatched_at = task.finished_at = None
    ASSETS_RETRIED.inc(len(selected))
    return job


async def _job_to_retry(
    session: AsyncSession, campaign_id: str, company_id: str, job_id: str | None
) -> Job:
    """The given job, else the latest finished one. Unknown and other company look the same."""
    query = select(Job).where(Job.campaign_id == campaign_id, Job.company_id == company_id)
    if job_id is not None:
        job = await session.scalar(query.where(Job.id == job_id))
        if job is None:
            raise NotFoundError("Job not found.")
    else:
        job = await session.scalar(
            query.where(Job.finished_at.is_not(None))
            .order_by(Job.finished_at.desc(), Job.created_at.desc())
            .limit(1)
        )
        if job is None:
            raise NotFoundError("No finished job to retry for this campaign.")
    if job.status not in RETRYABLE_JOBS:
        raise ConflictError(f"A {job.status} job cannot be retried.")
    return job
