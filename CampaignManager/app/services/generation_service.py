"""Job creation (BR3, BR5). Every query takes company_id explicitly (BR1).

Tasks are only stored here; publishing them to RabbitMQ comes with the dispatcher.
"""

from sqlalchemy import literal_column, select
from sqlalchemy.ext.asyncio import AsyncSession

from app.clients.auth import AuthClient
from app.clients.guidelines import GuidelinesClient
from app.core.errors import ConflictError, NotFoundError
from app.db.models import Brief, Campaign, Job, Task
from app.domain.asset_plan import build_plan
from app.domain.enums import AnalysisStatus, JobStatus, TaskStatus, TaskType


async def latest_brief(session: AsyncSession, campaign_id: str, company_id: str) -> Brief | None:
    return await session.scalar(
        select(Brief)
        .where(Brief.campaign_id == campaign_id, Brief.company_id == company_id)
        .order_by(Brief.uploaded_at.desc(), Brief.id.desc())
        .limit(1)
    )


async def create_job(
    session: AsyncSession,
    auth: AuthClient,
    guidelines: GuidelinesClient,
    *,
    campaign: Campaign,
    user_id: str,
    include_media: bool,
) -> tuple[Job, list[Task]]:
    """Check BR3, pin the brand profile and guideline versions (BR5), add job and tasks.

    Nothing is committed here: the caller commits job, tasks and idempotency key together.
    """
    company_id = campaign.company_id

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
