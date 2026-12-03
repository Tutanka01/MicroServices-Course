"""Campaign endpoints."""

from typing import Annotated

from fastapi import APIRouter, Depends, Query
from pydantic import BaseModel, ConfigDict, Field, StringConstraints, field_validator
from sqlalchemy.ext.asyncio import AsyncSession

from app.api.responses import errors
from app.core.security import CurrentUser, require_role
from app.db.database import get_session
from app.db.models import Campaign
from app.domain.enums import Channel
from app.services import campaign_service

router = APIRouter(prefix="/campaigns", tags=["campaigns"])

MARKETING_USER = require_role("marketing_user")


class CampaignCreate(BaseModel):
    model_config = ConfigDict(
        json_schema_extra={"examples": [{"name": "Spring launch", "channels": ["LINKEDIN", "WEB"]}]}
    )

    name: Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=200)]
    channels: list[Channel] = Field(min_length=1)

    @field_validator("channels")
    @classmethod
    def drop_duplicates(cls, channels: list[Channel]) -> list[Channel]:
        return list(dict.fromkeys(channels))  # keeps the order


class CampaignOut(BaseModel):
    model_config = ConfigDict(
        json_schema_extra={
            "examples": [
                {
                    "campaignId": "cmp_3f9c2a71d4e84b0f9a6e2c51b7d08e43",
                    "name": "Spring launch",
                    "channels": ["LINKEDIN", "WEB"],
                    "status": "CREATED",
                }
            ]
        }
    )

    campaignId: str
    name: str
    channels: list[Channel]
    status: str


class CampaignList(BaseModel):
    items: list[CampaignOut]
    page: int
    pageSize: int
    total: int


def _to_out(campaign: Campaign) -> CampaignOut:
    return CampaignOut(
        campaignId=campaign.id,
        name=campaign.name,
        channels=campaign.channels,
        status=campaign.status,
    )


@router.post("", status_code=201, summary="Create a campaign", responses=errors(400))
async def create_campaign(
    body: CampaignCreate,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
) -> CampaignOut:
    # company_id comes only from the token; any companyId in the body is ignored.
    campaign = await campaign_service.create_campaign(
        session, user.company_id, user.user_id, body.name, body.channels
    )
    return _to_out(campaign)


@router.get("", summary="List the campaigns of the company", responses=errors(400))
async def list_campaigns(
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
    page: Annotated[int, Query(ge=1, le=100_000)] = 1,  # caps the SQLite offset
    pageSize: Annotated[int, Query(ge=1, le=100)] = 20,
) -> CampaignList:
    campaigns, total = await campaign_service.list_campaigns(
        session, user.company_id, page, pageSize
    )
    return CampaignList(
        items=[_to_out(c) for c in campaigns], page=page, pageSize=pageSize, total=total
    )


@router.get("/{campaign_id}", summary="Get a campaign", responses=errors(404))
async def get_campaign(
    campaign_id: str,
    user: Annotated[CurrentUser, Depends(MARKETING_USER)],
    session: Annotated[AsyncSession, Depends(get_session)],
) -> CampaignOut:
    campaign = await campaign_service.get_campaign_for_company(
        session, campaign_id, user.company_id
    )
    return _to_out(campaign)
