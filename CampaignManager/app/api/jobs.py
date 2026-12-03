"""Generation job endpoints (FR8, BR3, BR5, Idempotency-Key)."""

from typing import Annotated

from fastapi import APIRouter, Depends, Header, Request
from pydantic import BaseModel
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.security import CurrentUser, require_role
from app.db.database import get_session
from app.services import campaign_service, generation_service, idempotency

router = APIRouter(prefix="/campaigns", tags=["jobs"])

MARKETING_USER = require_role("marketing_user")


class GenerateRequest(BaseModel):
    includeMedia: bool = False


class JobAccepted(BaseModel):
    jobId: str
    status: str
    statusUrl: str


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
        return JobAccepted(**stored)

    job, _ = await generation_service.create_job(
        session,
        request.app.state.auth_client,
        request.app.state.guidelines_client,
        campaign=campaign,
        user_id=user.user_id,
        include_media=body.includeMedia,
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
        return JobAccepted(**stored)
    return accepted
