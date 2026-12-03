"""Brief upload endpoint (FR4, BR2, BR6)."""

from typing import Annotated

from fastapi import APIRouter, Depends, Request
from pydantic import BaseModel
from sqlalchemy.ext.asyncio import AsyncSession
from starlette.datastructures import UploadFile

from app.core.errors import ValidationFailedError
from app.core.metrics import BRIEFS_UPLOADED
from app.core.security import CurrentUser, require_role
from app.db.database import get_session
from app.domain.brief_validation import (
    check_declared_size,
    display_name,
    read_limited,
    validate_brief,
)
from app.services import brief_service, campaign_service

router = APIRouter(prefix="/campaigns", tags=["briefs"])

MARKETING_USER = require_role("marketing_user")
# Room for the multipart boundaries and part headers around the file itself.
MULTIPART_OVERHEAD_BYTES = 64 * 1024

# The form is parsed by hand (see upload_brief), so the request body is declared here.
_MULTIPART_BODY = {
    "requestBody": {
        "required": True,
        "content": {
            "multipart/form-data": {
                "schema": {
                    "type": "object",
                    "required": ["file"],
                    "properties": {"file": {"type": "string", "format": "binary"}},
                }
            }
        },
    }
}


class BriefOut(BaseModel):
    briefId: str
    campaignId: str
    filename: str
    contentType: str
    sizeBytes: int
    analysisStatus: str


@router.post("/{campaign_id}/brief", status_code=202, openapi_extra=_MULTIPART_BODY)
async def upload_brief(
    campaign_id: str,
    request: Request,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
) -> BriefOut:
    settings = request.app.state.settings
    max_bytes = settings.max_brief_size_bytes

    # Every cheap check runs before the body is read: token, campaign, declared size, quota.
    await campaign_service.get_campaign_for_company(session, campaign_id, user.company_id)
    content_length = request.headers.get("content-length")
    check_declared_size(
        int(content_length) if content_length and content_length.isdigit() else None,
        max_bytes + MULTIPART_OVERHEAD_BYTES,
    )
    await brief_service.check_upload_quota(session, user.company_id, settings.max_uploads_per_hour)

    form = await request.form(max_files=1, max_fields=1)
    try:
        upload = form.get("file")
        if not isinstance(upload, UploadFile):
            raise ValidationFailedError("Send the brief as the multipart field 'file'.")
        content = await read_limited(upload.read, max_bytes)
        filename = display_name(upload.filename or "")
    finally:
        await form.close()

    content_type = validate_brief(filename, content)
    brief = await brief_service.save_brief(
        session,
        request.app.state.files_client,
        company_id=user.company_id,
        campaign_id=campaign_id,
        filename=filename,
        content_type=content_type,
        content=content,
    )
    BRIEFS_UPLOADED.inc()
    return BriefOut(
        briefId=brief.id,
        campaignId=campaign_id,
        filename=brief.filename,
        contentType=brief.content_type,
        sizeBytes=brief.size_bytes,
        analysisStatus=brief.analysis_status,
    )
