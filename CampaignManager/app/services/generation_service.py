"""Job creation (BR3, BR5). Every query takes company_id explicitly (BR1).

Jobs and tasks are only stored here; dispatch_service starts them and publishes the tasks.
"""

from sqlalchemy import func, literal_column, select
from sqlalchemy.ext.asyncio import AsyncSession

from app.clients.auth import AuthClient
from app.clients.guidelines import GuidelinesClient
from app.core.errors import ConflictError, NotFoundError, RateLimitError
from app.db.models import Brief, Campaign, Job, Task
from app.domain.asset_plan import build_plan
from app.domain.enums import AnalysisStatus, JobStatus, TaskStatus, TaskType

QUEUE_FULL_RETRY_S = 60


async def latest_brief(session: AsyncSession, campaign_id: str, company_id: str) -> Brief | None:
    return await session.scalar(
        select(Brief)
        .where(Brief.campaign_id == campaign_id, Brief.company_id == company_id)
        .order_by(Brief.uploaded_at.desc(), Brief.id.desc())
        .limit(1)
    )


async def check_queue_capacity(session: AsyncSession, company_id: str, max_queued: int) -> None:
    """Fair use (section 3.3): a company cannot pile up more than max_queued waiting jobs."""
    queued = await session.scalar(
        select(func.count())
        .select_from(Job)
        .where(Job.company_id == company_id, Job.status == JobStatus.QUEUED.value)
    )
    if queued >= max_queued:
        raise RateLimitError("Too many jobs are waiting. Try again later.", QUEUE_FULL_RETRY_S)


async def create_job(
    session: AsyncSession,
    auth: AuthClient,
    guidelines: GuidelinesClient,
    *,
    campaign: Campaign,
    user_id: str,
    include_media: bool,
    max_queued_jobs: int,
) -> tuple[Job, list[Task]]:
    """Check fair use and BR3, pin the brand profile and guideline versions (BR5), add job
    and tasks.

    Nothing is committed here: the caller commits job, tasks and idempotency key together.
    """
    company_id = campaign.company_id

    await check_queue_capacity(session, company_id, max_queued_jobs)

    # BR3: the latest brief must be analysed. Local check first, before any network call.
    brief = await latest_brief(session, campaign.id, company_id)
    if brief is None or brief.analysis_status != AnalysisStatus.ANALYSED:
        raise ConflictError("The brief is not analysed yet.")

    # BR3: the brand profile must be complete.
    try:
        profile = await auth.get_brand_profile(company_id)
    except NotFoundError as exc:
        raise ConflictError("The brand profile is incomplete.") from exc
    if not profile.is_complete:
        raise ConflictError("The brand profile is incomplete.")

    # BR5: pin the active guideline version of every channel of the campaign.
    active = await guidelines.get_active_versions()
    missing = [channel for channel in campaign.channels if channel not in active]
    if missing:
        raise ConflictError(f"No active guidelines for: {', '.join(missing)}.")

    job = Job(
        campaign_id=campaign.id,
        company_id=company_id,
        created_by=user_id,
        status=JobStatus.QUEUED.value,
        include_media=include_media,
        brand_profile_version=profile.version,
        guideline_versions={channel: active[channel] for channel in campaign.channels},
        analysis_snapshot=brief.analysis_summary,
    )
    session.add(job)
    await session.flush()  # assigns job.id for the tasks
    tasks = [
        Task(
            job_id=job.id,
            company_id=company_id,
            task_type=planned.task_type.value,
            channel=planned.channel.value,
            asset_kind=planned.asset_kind,
            status=TaskStatus.PENDING.value,
            attempt=0,
            run=1,
        )
        for planned in build_plan(campaign.channels, include_media)
    ]
    session.add_all(tasks)
    await session.flush()
    return job, tasks


async def get_job(
    session: AsyncSession, campaign_id: str, job_id: str, company_id: str
) -> tuple[Job, list[Task]]:
    """Job and its tasks. Unknown, wrong campaign and other company all look the same (S1)."""
    job = await session.scalar(
        select(Job).where(
            Job.id == job_id, Job.campaign_id == campaign_id, Job.company_id == company_id
        )
    )
    if job is None:
        raise NotFoundError("Job not found.")
    tasks = await session.scalars(
        select(Task)
        .where(Task.job_id == job.id, Task.company_id == company_id)
        .order_by(literal_column("tasks.rowid"))  # plan order: tasks are inserted in order
    )
    return job, list(tasks)


def is_asset(task: Task) -> bool:
    """Packaging is not an asset: it is not counted in the progress."""
    return task.task_type != TaskType.PACKAGING


MAX_LISTED_JOBS = 50


async def list_jobs(session: AsyncSession, campaign_id: str, company_id: str) -> list[Job]:
    """The latest jobs of a campaign, newest first (the caller checked the campaign)."""
    rows = await session.scalars(
        select(Job)
        .where(Job.campaign_id == campaign_id, Job.company_id == company_id)
        .order_by(Job.created_at.desc(), Job.id.desc())
        .limit(MAX_LISTED_JOBS)
    )
    return list(rows)


async def latest_jobs(
    session: AsyncSession, campaign_ids: list[str], company_id: str
) -> dict[str, Job]:
    """The newest job of each campaign that has one, in one query."""
    if not campaign_ids:
        return {}
    newest = (
        select(Job.campaign_id, func.max(Job.created_at).label("created_at"))
        .where(Job.company_id == company_id, Job.campaign_id.in_(campaign_ids))
        .group_by(Job.campaign_id)
        .subquery()
    )
    rows = await session.scalars(
        select(Job)
        .join(
            newest,
            (Job.campaign_id == newest.c.campaign_id) & (Job.created_at == newest.c.created_at),
        )
        .where(Job.company_id == company_id)
        .order_by(Job.id.desc())
    )
    latest: dict[str, Job] = {}
    for job in rows:  # same created_at twice: keep one, always the same
        latest.setdefault(job.campaign_id, job)
    return latest


async def asset_status_counts(
    session: AsyncSession, job_ids: list[str], company_id: str
) -> dict[str, dict[str, int]]:
    """job id -> {task status: number of asset tasks}, packaging excluded."""
    if not job_ids:
        return {}
    rows = await session.execute(
        select(Task.job_id, Task.status, func.count())
        .where(
            Task.company_id == company_id,
            Task.job_id.in_(job_ids),
            Task.task_type != TaskType.PACKAGING.value,
        )
        .group_by(Task.job_id, Task.status)
    )
    counts: dict[str, dict[str, int]] = {job_id: {} for job_id in job_ids}
    for job_id, status, count in rows:
        counts[job_id][status] = count
    return counts


FINISHED_WITH_PACKAGE = (JobStatus.SUCCEEDED.value, JobStatus.PARTIALLY_SUCCEEDED.value)


async def package_job(
    session: AsyncSession, campaign_id: str, company_id: str, job_id: str | None = None
) -> tuple[Job, list[Task]]:
    """The finished job whose package is delivered (D4): the given one, else the latest.

    No package yet, unknown job and other company all answer 404 (S1).
    """
    query = select(Job).where(
        Job.campaign_id == campaign_id,
        Job.company_id == company_id,
        Job.status.in_(FINISHED_WITH_PACKAGE),
        Job.package_file_id.is_not(None),
    )
    if job_id is not None:
        query = query.where(Job.id == job_id)
    job = await session.scalar(
        query.order_by(Job.finished_at.desc(), Job.created_at.desc()).limit(1)
    )
    if job is None:
        raise NotFoundError("No package available for this campaign.")
    _, tasks = await get_job(session, campaign_id, job.id, company_id)
    return job, tasks
