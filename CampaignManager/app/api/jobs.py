"""Generation job endpoints: create, status and retry (FR8, FR10, BR3, BR5)."""

from datetime import datetime
from typing import Annotated

from fastapi import APIRouter, Depends, Header, Request
from pydantic import BaseModel, Field
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.metrics import IDEMPOTENT_REPLAYS, JOBS_CREATED
from app.core.security import CurrentUser, require_role
from app.db.database import get_session
from app.db.models import Task
from app.domain.enums import TaskStatus
from app.services import campaign_service, generation_service, idempotency, retry_service

router = APIRouter(prefix="/campaigns", tags=["jobs"])

MARKETING_USER = require_role("marketing_user")


class TaskError(BaseModel):
    code: str | None
    message: str | None


class TaskOut(BaseModel):
    taskId: str
    taskType: str
    channel: str | None
    assetKind: str | None
    status: str
    attempt: int
    run: int
    error: TaskError | None


class Progress(BaseModel):
    total: int
    succeeded: int
    failed: int
    pending: int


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
    includeMedia: bool = False


class JobAccepted(BaseModel):
    jobId: str
    status: str
    statusUrl: str


class RetryRequest(BaseModel):
    jobId: str | None = None  # default: the latest finished job of the campaign
    failedAssetIds: list[str] | None = Field(default=None, max_length=50)  # default: all failed


@router.post("/{campaign_id}/generate", status_code=202)
async def generate(
    campaign_id: str,
    request: Request,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    body: GenerateRequest | None = None,
) -> JobAccepted:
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
    return TaskOut(
        taskId=task.id,
        taskType=task.task_type,
        channel=task.channel,
        assetKind=task.asset_kind,
        status=task.status,
        attempt=task.attempt,
        run=task.run,
        error=error,
    )


@router.get("/{campaign_id}/jobs/{job_id}")
async def get_job(
    campaign_id: str,
    job_id: str,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
) -> JobOut:
    # Local reads only, no call to other services (P1: p95 < 500 ms).
    job, tasks = await generation_service.get_job(session, campaign_id, job_id, user.company_id)
    statuses = [t.status for t in tasks if generation_service.is_asset(t)]
    succeeded = statuses.count(TaskStatus.SUCCEEDED)
    failed = statuses.count(TaskStatus.FAILED)
    return JobOut(
        jobId=job.id,
        campaignId=job.campaign_id,
        status=job.status,
        includeMedia=job.include_media,
        progress=Progress(
            total=len(statuses),
            succeeded=succeeded,
            failed=failed,
            pending=len(statuses) - succeeded - failed,
        ),
        tasks=[_task_out(t) for t in tasks],
        createdAt=job.created_at,
        startedAt=job.started_at,
        finishedAt=job.finished_at,
    )


@router.post("/{campaign_id}/retry", status_code=202)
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
