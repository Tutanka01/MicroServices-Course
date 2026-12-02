"""Campaign endpoints."""

from typing import Annotated

from fastapi import APIRouter, Depends
from pydantic import BaseModel, Field, StringConstraints, field_validator
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.security import CurrentUser, require_role
from app.db.database import get_session
from app.domain.enums import Channel
from app.services import campaign_service

router = APIRouter(prefix="/campaigns", tags=["campaigns"])

MARKETING_USER = require_role("marketing_user")


class CampaignCreate(BaseModel):
    name: Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=200)]
    channels: list[Channel] = Field(min_length=1)

    @field_validator("channels")
    @classmethod
    def drop_duplicates(cls, channels: list[Channel]) -> list[Channel]:
        return list(dict.fromkeys(channels))  # keeps the order


class CampaignOut(BaseModel):
    campaignId: str
    name: str
    channels: list[Channel]
    status: str


@router.post("", status_code=201)
async def create_campaign(
    body: CampaignCreate,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
) -> CampaignOut:
    # company_id comes only from the token; any companyId in the body is ignored.
    campaign = await campaign_service.create_campaign(
        session, user.company_id, user.user_id, body.name, body.channels
    )
    return CampaignOut(
        campaignId=campaign.id,
        name=campaign.name,
        channels=campaign.channels,
        status=campaign.status,
    )
