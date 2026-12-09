"""Generation job endpoints: create, status and retry (FR8, FR10, BR3, BR5)."""

from datetime import datetime
from typing import Annotated

from fastapi import APIRouter, Depends, Header, Request
from pydantic import BaseModel, ConfigDict, Field, ValidationError
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession

from app.api.responses import errors
from app.core.metrics import IDEMPOTENT_REPLAYS, JOBS_CREATED
from app.core.security import CurrentUser, require_role
from app.db.database import get_session
from app.db.models import Job, Task
from app.domain.enums import TaskStatus
from app.services import campaign_service, generation_service, idempotency, retry_service

router = APIRouter(prefix="/campaigns", tags=["jobs"])

MARKETING_USER = require_role("marketing_user")


class TaskError(BaseModel):
    code: str | None
    message: str | None


class TaskOutput(BaseModel):
    """A file of a succeeded task. Download it with GET /api/v1/files/{fileId}/download."""

    fileId: str
    kind: str
    contentType: str
    sizeBytes: int


class TaskOut(BaseModel):
    taskId: str
    taskType: str
    channel: str | None
    assetKind: str | None
    status: str
    attempt: int
    run: int
    error: TaskError | None
    outputs: list[TaskOutput] = []


class Progress(BaseModel):
    total: int
    succeeded: int
    failed: int
    pending: int


def progress_of(statuses: list[str]) -> Progress:
    """Progress of a job from the statuses of its asset tasks (packaging excluded)."""
    succeeded = statuses.count(TaskStatus.SUCCEEDED)
    failed = statuses.count(TaskStatus.FAILED)
    return Progress(
        total=len(statuses),
        succeeded=succeeded,
        failed=failed,
        pending=len(statuses) - succeeded - failed,
    )


def progress_from_counts(counts: dict[str, int]) -> Progress:
    succeeded = counts.get(TaskStatus.SUCCEEDED, 0)
    failed = counts.get(TaskStatus.FAILED, 0)
    total = sum(counts.values())
    return Progress(
        total=total, succeeded=succeeded, failed=failed, pending=total - succeeded - failed
    )


class JobSummary(BaseModel):
    """A job without its tasks, for lists."""

    jobId: str
    status: str
    includeMedia: bool
    progress: Progress
    createdAt: datetime
    finishedAt: datetime | None


class JobList(BaseModel):
    items: list[JobSummary]


def job_summary(job: Job, progress: Progress) -> JobSummary:
    return JobSummary(
        jobId=job.id,
        status=job.status,
        includeMedia=job.include_media,
        progress=progress,
        createdAt=job.created_at,
        finishedAt=job.finished_at,
    )


class JobOut(BaseModel):
    jobId: str
    campaignId: str
    status: str
    includeMedia: bool
    progress: Progress
    tasks: list[TaskOut]
    createdAt: datetime
    startedAt: datetime | None
    finishedAt: datetime | None


class GenerateRequest(BaseModel):
    model_config = ConfigDict(json_schema_extra={"examples": [{"includeMedia": True}]})

    includeMedia: bool = False


class JobAccepted(BaseModel):
    model_config = ConfigDict(
        json_schema_extra={
            "examples": [
                {
                    "jobId": "job_8b1e4d27c6a94f3e8d05a7c2e91f6b30",
                    "status": "QUEUED",
                    "statusUrl": "/api/v1/campaigns/cmp_3f9c2a71d4e84b0f9a6e2c51b7d08e43"
                    "/jobs/job_8b1e4d27c6a94f3e8d05a7c2e91f6b30",
                }
            ]
        }
    )

    jobId: str
    status: str
    statusUrl: str


class RetryRequest(BaseModel):
    model_config = ConfigDict(
        json_schema_extra={
            "examples": [
                {
                    "jobId": "job_8b1e4d27c6a94f3e8d05a7c2e91f6b30",
                    "failedAssetIds": ["task_c47a9e13b2d84f6a9e0c3b75d18a2f64"],
                }
            ]
        }
    )

    jobId: str | None = None  # default: the latest finished job of the campaign
    failedAssetIds: list[str] | None = Field(default=None, max_length=50)  # default: all failed


@router.post(
    "/{campaign_id}/generate",
    status_code=202,
    summary="Start a generation job",
    responses=errors(
        400,
        404,
        409,
        429,
        503,
        e400="Missing or invalid Idempotency-Key, or invalid body.",
        e409="Brief not analysed, brand profile incomplete, no active guideline for a channel, "
        "or the Idempotency-Key was used with a different request.",
        e429="The company already has 100 queued jobs (BR6).",
        e503="The Auth or Best Practices service is unavailable.",
    ),  # fmt: skip
)
async def generate(
    campaign_id: str,
    request: Request,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    body: GenerateRequest | None = None,
) -> JobAccepted:
    """Create a job with one task per asset of the campaign channels, pinning the brand profile
    and guideline versions (BR5). Repeating the same Idempotency-Key returns the same job.
    Poll its statusUrl."""
    key = idempotency.require_key(idempotency_key)
    body = body or GenerateRequest()
    ttl_hours = request.app.state.settings.idempotency_key_ttl_hours
    campaign = await campaign_service.get_campaign_for_company(
        session, campaign_id, user.company_id
    )

    req_hash = idempotency.request_hash(campaign_id, body.model_dump())
    stored = await idempotency.replay(session, user.company_id, key, req_hash, ttl_hours)
    if stored is not None:
        IDEMPOTENT_REPLAYS.inc()
        return JobAccepted(**stored)

    job, _ = await generation_service.create_job(
        session,
        request.app.state.auth_client,
        request.app.state.guidelines_client,
        campaign=campaign,
        user_id=user.user_id,
        include_media=body.includeMedia,
        max_queued_jobs=request.app.state.settings.max_queued_jobs_per_company,
    )
    accepted = JobAccepted(
        jobId=job.id,
        status=job.status,
        statusUrl=f"/api/v1/campaigns/{campaign_id}/jobs/{job.id}",
    )
    idempotency.remember(session, user.company_id, key, req_hash, job.id, accepted.model_dump())
    try:
        await session.commit()  # job, tasks and key together
    except IntegrityError:
        # A concurrent request with the same key committed first: answer with its job.
        await session.rollback()
        stored = await idempotency.replay(session, user.company_id, key, req_hash, ttl_hours)
        if stored is None:
            raise
        IDEMPOTENT_REPLAYS.inc()
        return JobAccepted(**stored)
    JOBS_CREATED.inc()
    request.app.state.dispatch_wake.set()  # start it now if the company has a free slot
    return accepted


def _task_out(task: Task) -> TaskOut:
    error = None
    if task.error_code or task.error_message:
        error = TaskError(code=task.error_code, message=task.error_message)
    outputs = []
    if task.status == TaskStatus.SUCCEEDED:
        for item in task.output_files or []:
            try:
                outputs.append(TaskOutput.model_validate(item))
            except ValidationError:  # stored by an older version: skip it, keep the status
                continue
    return TaskOut(
        taskId=task.id,
        taskType=task.task_type,
        channel=task.channel,
        assetKind=task.asset_kind,
        status=task.status,
        attempt=task.attempt,
        run=task.run,
        error=error,
        outputs=outputs,
    )


@router.get(
    "/{campaign_id}/jobs",
    summary="List the jobs of a campaign",
    responses=errors(404),
)
async def list_jobs(
    campaign_id: str,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
) -> JobList:
    """The latest 50 jobs of the campaign, newest first, without their tasks. Get one with
    GET /jobs/{jobId}."""
    await campaign_service.get_campaign_for_company(session, campaign_id, user.company_id)
    jobs = await generation_service.list_jobs(session, campaign_id, user.company_id)
    counts = await generation_service.asset_status_counts(
        session, [job.id for job in jobs], user.company_id
    )
    return JobList(items=[job_summary(job, progress_from_counts(counts[job.id])) for job in jobs])


@router.get(
    "/{campaign_id}/jobs/{job_id}",
    summary="Get a job and the status of its tasks",
    responses=errors(404),
)
async def get_job(
    campaign_id: str,
    job_id: str,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
) -> JobOut:
    # Local reads only, no call to other services (P1: p95 < 500 ms).
    job, tasks = await generation_service.get_job(session, campaign_id, job_id, user.company_id)
    statuses = [t.status for t in tasks if generation_service.is_asset(t)]
    return JobOut(
        jobId=job.id,
        campaignId=job.campaign_id,
        status=job.status,
        includeMedia=job.include_media,
        progress=progress_of(statuses),
        tasks=[_task_out(t) for t in tasks],
        createdAt=job.created_at,
        startedAt=job.started_at,
        finishedAt=job.finished_at,
    )


@router.post(
    "/{campaign_id}/retry",
    status_code=202,
    summary="Retry the failed assets of a finished job",
    responses=errors(
        400,
        404,
        409,
        429,
        e409="The job is not finished, has nothing to retry, is already being retried, "
        "or an asset in failedAssetIds did not fail.",
        e429="The company already has 100 queued jobs (BR6).",
    ),  # fmt: skip
)
async def retry(
    campaign_id: str,
    request: Request,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
    body: RetryRequest | None = None,
) -> JobAccepted:
    """Run the failed assets of a finished job again (all, or `failedAssetIds`), with the
    versions it pinned. The job goes back to QUEUED; poll its statusUrl."""
    body = body or RetryRequest()
    await campaign_service.get_campaign_for_company(session, campaign_id, user.company_id)
    job = await retry_service.retry_job(
        session,
        campaign_id=campaign_id,
        company_id=user.company_id,
        job_id=body.jobId,
        task_ids=body.failedAssetIds,
        max_queued_jobs=request.app.state.settings.max_queued_jobs_per_company,
    )
    await session.commit()
    request.app.state.dispatch_wake.set()
    return JobAccepted(
        jobId=job.id, status=job.status, statusUrl=f"/api/v1/campaigns/{campaign_id}/jobs/{job.id}"
    )
