"""Campaign business logic. Every query takes company_id explicitly (BR1)."""

from sqlalchemy import func, select
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.errors import NotFoundError
from app.db.models import Campaign
from app.domain.enums import CampaignStatus, Channel


async def create_campaign(
    session: AsyncSession,
    company_id: str,
    created_by: str,
    name: str,
    channels: list[Channel],
) -> Campaign:
    campaign = Campaign(
        company_id=company_id,
        created_by=created_by,
        name=name,
        channels=[channel.value for channel in channels],
        status=CampaignStatus.CREATED.value,
    )
    session.add(campaign)
    await session.commit()
    return campaign


async def get_campaign_for_company(
    session: AsyncSession, campaign_id: str, company_id: str
) -> Campaign:
    campaign = await session.scalar(
        select(Campaign).where(Campaign.id == campaign_id, Campaign.company_id == company_id)
    )
    if campaign is None:  # missing and "belongs to another company" look the same (S1)
        raise NotFoundError("Campaign not found.")
    return campaign


async def list_campaigns(
    session: AsyncSession, company_id: str, page: int, page_size: int
) -> tuple[list[Campaign], int]:
    scope = Campaign.company_id == company_id
    total = await session.scalar(select(func.count()).select_from(Campaign).where(scope))
    rows = await session.scalars(
        select(Campaign)
        .where(scope)
        .order_by(Campaign.created_at.desc(), Campaign.id)  # id breaks ties so pages never overlap
        .limit(page_size)
        .offset((page - 1) * page_size)
    )
    return list(rows), total or 0
