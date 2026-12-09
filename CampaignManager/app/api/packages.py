"""Package download endpoint (FR12, BR8, D4)."""

from typing import Annotated

from fastapi import APIRouter, Depends, Query, Request
from pydantic import BaseModel
from sqlalchemy.ext.asyncio import AsyncSession

from app.api.responses import errors
from app.core.security import CurrentUser, require_role
from app.db.database import get_session
from app.services import campaign_service, generation_service

router = APIRouter(prefix="/campaigns", tags=["packages"])

MARKETING_USER = require_role("marketing_user")


class ManifestItem(BaseModel):
    taskId: str
    channel: str | None
    assetKind: str | None
    status: str
    errorCode: str | None


class PackageOut(BaseModel):
    jobId: str
    jobStatus: str
    url: str
    expiresAt: str
    manifest: list[ManifestItem]


@router.get(
    "/{campaign_id}/package",
    summary="Get the download link of the campaign package",
    responses=errors(
        400,
        404,
        503,
        e404="Campaign or job not found, or no packaged job yet.",
        e503="The File Service is unavailable.",
    ),  # fmt: skip
)
async def get_package(
    campaign_id: str,
    request: Request,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
    jobId: Annotated[str | None, Query(max_length=64)] = None,
) -> PackageOut:
    """Personal link valid for 15 minutes (BR8) to the package of the latest finished job,
    or of `jobId`. Ask for it when the user clicks Download."""
    await campaign_service.get_campaign_for_company(session, campaign_id, user.company_id)
    job, tasks = await generation_service.package_job(session, campaign_id, user.company_id, jobId)
    # Personal link, valid 15 minutes (BR8). Asked on each call, so the frontend requests it
    # when the user clicks Download, not when the page loads.
    link = await request.app.state.files_client.create_download_link(
        file_id=job.package_file_id, company_id=user.company_id, user_id=user.user_id
    )
    return PackageOut(
        jobId=job.id,
        jobStatus=job.status,
        url=link.url,
        expiresAt=link.expires_at,
        manifest=[
            ManifestItem(
                taskId=t.id,
                channel=t.channel,
                assetKind=t.asset_kind,
                status=t.status,
                errorCode=t.error_code,
            )
            for t in tasks
            if generation_service.is_asset(t)
        ],
    )
