"""Campaign business logic. Every query takes company_id explicitly (BR1)."""

from sqlalchemy.ext.asyncio import AsyncSession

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
