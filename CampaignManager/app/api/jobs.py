"""Generation job endpoints (FR8, BR3, BR5)."""

from typing import Annotated

from fastapi import APIRouter, Depends, Request
from pydantic import BaseModel
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.security import CurrentUser, require_role
from app.db.database import get_session
from app.services import campaign_service, generation_service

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
    body: GenerateRequest | None = None,
) -> JobAccepted:
    body = body or GenerateRequest()
    campaign = await campaign_service.get_campaign_for_company(
        session, campaign_id, user.company_id
    )
    job, _ = await generation_service.create_job(
        session,
        request.app.state.auth_client,
        request.app.state.guidelines_client,
        campaign=campaign,
        user_id=user.user_id,
        include_media=body.includeMedia,
    )
    return JobAccepted(
        jobId=job.id,
        status=job.status,
        statusUrl=f"/api/v1/campaigns/{campaign_id}/jobs/{job.id}",
    )
