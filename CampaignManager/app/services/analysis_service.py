"""Brief analysis: request it when a brief is uploaded and read its state (FR5).

An analysis has no job row. The brief id is both the jobId and the taskId of
campaign.analysis.requested, so the result (campaign.task.succeeded / failed with taskType
BRIEF_ANALYSIS) finds its brief by taskId. A new upload is a new brief, so run and attempt
are always 1; the analysis worker retries by itself.
"""

import uuid

import structlog
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.errors import NotFoundError
from app.db.models import Brief
from app.messaging.broker import ANALYSIS_QUEUE, Broker
from app.messaging.messages import AnalysisInput, AnalysisRequested
from app.messaging.publisher import publish
from app.services import campaign_service
from app.services.generation_service import latest_brief


def current_correlation_id() -> str:
    """The X-Correlation-ID of the request being served, or a new one outside a request."""
    return structlog.contextvars.get_contextvars().get("correlation_id") or uuid.uuid4().hex


async def request_analysis(broker: Broker | None, brief: Brief, timeout_s: float) -> None:
    """Publish campaign.analysis.requested and wait for the broker ack (503 otherwise)."""
    message = AnalysisRequested(
        job_id=brief.id,
        task_id=brief.id,
        campaign_id=brief.campaign_id,
        company_id=brief.company_id,
        run=1,
        attempt=1,
        correlation_id=current_correlation_id(),
        input=AnalysisInput(brief_file_id=brief.file_id),
    )
    await publish(broker, ANALYSIS_QUEUE, message, timeout_s)


async def get_analysis(session: AsyncSession, campaign_id: str, company_id: str) -> Brief:
    """Latest brief of the campaign with its analysis state; 404 when there is none."""
    await campaign_service.get_campaign_for_company(session, campaign_id, company_id)
    brief = await latest_brief(session, campaign_id, company_id)
    if brief is None:
        raise NotFoundError("No brief has been uploaded for this campaign.")
    return brief
