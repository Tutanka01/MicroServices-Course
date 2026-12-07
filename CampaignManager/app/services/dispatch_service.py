"""Fair use and task dispatch (BR4, section 3.3).

A job waits in QUEUED until its company has a free slot: at most `max_running` jobs per
company are RUNNING or PACKAGING at once, so one company cannot fill the workers' queues.
Each company has its own slots, so a company with many queued jobs never delays another.

Then every PENDING task of a RUNNING job is claimed and published:
- claim: PENDING -> DISPATCHED, attempt 1, committed before publishing, so the two replicas
  never publish the same task;
- publish: TEXT_GENERATION to campaign.generation, MEDIA_GENERATION to campaign.media, and
  PACKAGING (once every asset is final, see job_service) to campaign.package;
- a failed publish (broker down, queue full) puts the task back to PENDING for the next run.
If the process dies between the claim and the ack, the task stays DISPATCHED without a
message; the watchdog (commit 26) times it out.

Every statement that takes a slot or a task is a single conditional UPDATE, so it stays
correct when both replicas run the dispatcher at the same time.
"""

from datetime import datetime

import structlog
from pydantic import ValidationError
from sqlalchemy import and_, func, literal_column, or_, select, update
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker
from sqlalchemy.orm import aliased

from app.core.errors import ServiceUnavailableError
from app.core.metrics import TASKS_DISPATCHED
from app.db.models import Campaign, Job, Task, utcnow
from app.domain.enums import JobStatus, TaskStatus, TaskType
from app.messaging.broker import GENERATION_QUEUE, MEDIA_QUEUE, PACKAGE_QUEUE, Broker
from app.messaging.messages import (
    MAX_PROMPT_CHARS,
    BriefSummary,
    GenerationInput,
    GenerationRequested,
    MediaInput,
    MediaRequested,
    Outgoing,
    PackageAsset,
    PackageAssetError,
    PackageInput,
    PackageRequested,
)
from app.messaging.publisher import publish
from app.services import job_service

ACTIVE = (JobStatus.RUNNING.value, JobStatus.PACKAGING.value)  # jobs that hold a slot
ASSET_QUEUES = {
    TaskType.TEXT_GENERATION.value: GENERATION_QUEUE,
    TaskType.MEDIA_GENERATION.value: MEDIA_QUEUE,
}
QUEUES = {**ASSET_QUEUES, TaskType.PACKAGING.value: PACKAGE_QUEUE}
INVALID_TASK_CODE = "INVALID_MESSAGE"
INVALID_TASK_MESSAGE = "The task could not be prepared."
UNKNOWN_FAILURE = ("INTERNAL_ERROR", "The asset could not be generated.")

log = structlog.get_logger()


async def start_queued_jobs(session: AsyncSession, max_running: int) -> list[str]:
    """Move the oldest QUEUED jobs of every company to RUNNING while it has free slots."""
    companies = await session.scalars(
        select(Job.company_id).where(Job.status == JobStatus.QUEUED.value).distinct()
    )
    started: list[str] = []
    for company_id in companies.all():
        other = aliased(Job)
        active_of_company = (
            select(func.count())
            .select_from(other)
            .where(other.company_id == company_id, other.status.in_(ACTIVE))
            .scalar_subquery()
        )
        candidates = await session.scalars(
            select(Job.id)
            .where(Job.company_id == company_id, Job.status == JobStatus.QUEUED.value)
            .order_by(Job.created_at, Job.id)
            .limit(max_running)
        )
        for job_id in candidates.all():
            result = await session.execute(
                update(Job)
                .where(
                    Job.id == job_id,
                    Job.status == JobStatus.QUEUED.value,
                    active_of_company < max_running,
                )
                .values(status=JobStatus.RUNNING.value, started_at=utcnow())
            )
            if result.rowcount != 1:
                break  # the company is at its limit
            started.append(job_id)
    for job_id in started:
        # A retried job whose assets are all final only needs packaging again.
        await job_service.advance_job(session, job_id)
    await session.commit()
    for job_id in started:
        log.info("job_started", job_id=job_id)
    return started


async def dispatch_pending_tasks(
    sessionmaker: async_sessionmaker, broker: Broker, timeout_s: float, batch_size: int
) -> int:
    """Claim and publish up to `batch_size` PENDING tasks, oldest job first: asset tasks of
    RUNNING jobs and packaging tasks of PACKAGING jobs.

    Stops at the first failed publish: the broker is the problem, the next run retries.
    """
    async with sessionmaker() as session:
        rows = (
            await session.execute(
                select(Task, Job)
                .join(Job, Job.id == Task.job_id)
                .where(
                    Task.status == TaskStatus.PENDING.value,
                    or_(
                        and_(
                            Job.status == JobStatus.RUNNING.value,
                            Task.task_type.in_(list(ASSET_QUEUES)),
                        ),
                        and_(
                            Job.status == JobStatus.PACKAGING.value,
                            Task.task_type == TaskType.PACKAGING.value,
                        ),
                    ),
                )
                .order_by(Job.started_at, Job.id, literal_column("tasks.rowid"))
                .limit(batch_size)
            )
        ).all()

    published = 0
    for task, job in rows:
        try:
            if task.task_type == TaskType.PACKAGING.value:
                async with sessionmaker() as session:
                    message = await build_package_message(session, job, task)
            else:
                message = build_message(job, task)
        except ValidationError:
            log.exception("task_invalid", task_id=task.id, job_id=job.id)
            async with sessionmaker() as session:
                await _fail_invalid_task(session, task.id, job.id)
            continue
        async with sessionmaker() as session:
            claimed_at = await _claim(session, task.id)
        if claimed_at is None:
            continue  # the other replica took it
        try:
            await publish(broker, QUEUES[task.task_type], message, timeout_s)
        except ServiceUnavailableError:
            async with sessionmaker() as session:
                await _release(session, task.id, claimed_at)
            break
        TASKS_DISPATCHED.labels(task.task_type).inc()
        published += 1
    return published


def build_message(job: Job, task: Task) -> Outgoing:
    """The request of one asset task, from the versions and analysis frozen in the job."""
    analysis = BriefSummary.model_validate(job.analysis_snapshot)
    common = {
        "job_id": job.id,
        "task_id": task.id,
        "campaign_id": job.campaign_id,
        "company_id": job.company_id,
        "run": task.run,
        "attempt": 1,  # the worker counts the retries of a run
        "correlation_id": job.id,  # one id to follow the whole job in every service's logs
    }
    pinned = {
        "brand_profile_version": job.brand_profile_version,
        "guideline_version": (job.guideline_versions or {}).get(task.channel),
        "analysis": analysis,
    }
    if task.task_type == TaskType.MEDIA_GENERATION.value:
        prompt = media_prompt(analysis, task.channel)
        media_input = MediaInput(**pinned, prompt=prompt)
        return MediaRequested(**common, channel=task.channel, input=media_input)
    text_input = GenerationInput(**pinned, channel=task.channel, asset_kind=task.asset_kind)
    return GenerationRequested(**common, input=text_input)


async def build_package_message(session: AsyncSession, job: Job, task: Task) -> PackageRequested:
    """Every asset of the job, the failed ones with their error, for the ZIP and its manifest."""
    campaign = await session.get(Campaign, job.campaign_id)
    assets, _ = await job_service.job_tasks(session, job.id)
    items = []
    for asset in assets:
        succeeded = asset.status == TaskStatus.SUCCEEDED.value
        code, message = asset.error_code, asset.error_message
        output = (asset.output_files or [{}])[0] if succeeded else {}
        items.append(
            PackageAsset(
                task_id=asset.id,
                task_type=asset.task_type,
                channel=asset.channel,
                asset_kind=asset.asset_kind,
                status=TaskStatus.SUCCEEDED.value if succeeded else TaskStatus.FAILED.value,
                guideline_version=(job.guideline_versions or {}).get(asset.channel),
                file_id=output.get("fileId"),
                content_type=output.get("contentType"),
                size_bytes=output.get("sizeBytes"),
                error=None
                if succeeded
                else PackageAssetError(
                    code=code or UNKNOWN_FAILURE[0], message=message or UNKNOWN_FAILURE[1]
                ),
            )
        )
    return PackageRequested(
        job_id=job.id,
        task_id=task.id,
        campaign_id=job.campaign_id,
        company_id=job.company_id,
        run=task.run,
        attempt=1,
        correlation_id=job.id,
        input=PackageInput(
            campaign_name=campaign.name,
            brand_profile_version=job.brand_profile_version,
            assets=items,
        ),
    )


def media_prompt(analysis: BriefSummary, channel: str) -> str:
    """A plain image prompt built from the brief analysis only (no user free text)."""
    parts = [f"Marketing image for a {channel.title()} campaign.", analysis.summary]
    parts.append("Key messages: " + "; ".join(analysis.key_messages) + ".")
    if analysis.target_audience:
        parts.append(f"Audience: {analysis.target_audience}.")
    if analysis.tone:
        parts.append(f"Tone: {analysis.tone}.")
    return " ".join(parts)[:MAX_PROMPT_CHARS]


async def _claim(session: AsyncSession, task_id: str) -> datetime | None:
    now = utcnow()
    result = await session.execute(
        update(Task)
        .where(Task.id == task_id, Task.status == TaskStatus.PENDING.value)
        .values(status=TaskStatus.DISPATCHED.value, attempt=1, dispatched_at=now,
                last_update_at=now)
    )  # fmt: skip
    await session.commit()
    return now if result.rowcount == 1 else None


async def _release(session: AsyncSession, task_id: str, claimed_at: datetime) -> None:
    """Undo our own claim only: a result may already have moved the task on."""
    await session.execute(
        update(Task)
        .where(
            Task.id == task_id,
            Task.status == TaskStatus.DISPATCHED.value,
            Task.dispatched_at == claimed_at,
        )
        .values(status=TaskStatus.PENDING.value, attempt=0, dispatched_at=None)
    )
    await session.commit()


async def _fail_invalid_task(session: AsyncSession, task_id: str, job_id: str) -> None:
    """A task whose message cannot be built would be retried forever: fail it instead."""
    now = utcnow()
    await session.execute(
        update(Task)
        .where(Task.id == task_id, Task.status == TaskStatus.PENDING.value)
        .values(status=TaskStatus.FAILED.value, error_code=INVALID_TASK_CODE,
                error_message=INVALID_TASK_MESSAGE, finished_at=now, last_update_at=now)
    )  # fmt: skip
    await job_service.advance_job(session, job_id)
    await session.commit()
