"""Brief analysis: request it when a brief is uploaded and read its state (FR5).

An analysis has no job row. The brief id is both the jobId and the taskId of
campaign.analysis.requested, so the result (campaign.task.succeeded / failed with taskType
BRIEF_ANALYSIS) finds its brief by taskId. A new upload is a new brief, so run and attempt
are always 1; the analysis worker retries by itself.
"""

import uuid

import structlog
from pydantic import ValidationError
from sqlalchemy import select, update
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.errors import NotFoundError
from app.db.models import Brief, Campaign, utcnow
from app.domain.enums import AnalysisStatus, CampaignStatus
from app.messaging.broker import ANALYSIS_QUEUE, Broker
from app.messaging.messages import (
    STARTED,
    SUCCEEDED,
    AnalysisInput,
    AnalysisRequested,
    BriefSummary,
    ResultEvent,
)
from app.messaging.publisher import publish
from app.services import campaign_service
from app.services.generation_service import latest_brief

TASK_TYPE = "BRIEF_ANALYSIS"
WAITING = (AnalysisStatus.PENDING.value, AnalysisStatus.ANALYSING.value)
# Shown when the worker's output is unusable; the worker's own messages are already user-safe.
ANALYSIS_FAILED_MESSAGE = "The brief could not be analysed. Upload it again or try another file."
ANALYSIS_TIMEOUT_MESSAGE = "The brief analysis took too long. Upload the brief again."

log = structlog.get_logger()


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


async def apply_result(session: AsyncSession, event: ResultEvent) -> None:
    """Record a BRIEF_ANALYSIS result on its brief, and on the campaign if it is the latest.

    Only a brief still waiting (PENDING or ANALYSING) changes, so a late or repeated result
    never overwrites a final state. The caller commits.
    """
    if event.message_type == STARTED:
        return  # nothing to record: the brief is ANALYSING since the request was acked
    brief = await session.scalar(
        select(Brief).where(
            Brief.id == event.task_id,
            Brief.company_id == event.company_id,  # BR1: the event cannot cross tenants
            Brief.campaign_id == event.campaign_id,
        )
    )
    if brief is None:  # the upload was rolled back after the request was acked
        log.warning("analysis_result_for_unknown_brief", brief_id=event.task_id)
        return
    if brief.analysis_status not in WAITING:
        log.info("analysis_result_ignored", brief_id=brief.id, status=brief.analysis_status)
        return

    summary = _summary(event) if event.message_type == SUCCEEDED else None
    if summary is not None:
        brief.analysis_status = AnalysisStatus.ANALYSED.value
        brief.analysis_summary = summary
        brief.analysed_at = event.occurred_at
        campaign_status = CampaignStatus.ANALYSED
    else:
        brief.analysis_status = AnalysisStatus.FAILED.value
        brief.analysis_error = event.error.message if event.error else ANALYSIS_FAILED_MESSAGE
        campaign_status = CampaignStatus.ANALYSIS_FAILED

    await _move_campaign(session, brief, campaign_status)


async def fail_timed_out(session: AsyncSession, brief: Brief) -> None:
    """Watchdog: the analysis never answered. The caller checked the brief is still waiting."""
    brief.analysis_status = AnalysisStatus.FAILED.value
    brief.analysis_error = ANALYSIS_TIMEOUT_MESSAGE
    await _move_campaign(session, brief, CampaignStatus.ANALYSIS_FAILED)


async def _move_campaign(session: AsyncSession, brief: Brief, status: CampaignStatus) -> None:
    """Give the campaign the outcome of its latest brief; an older brief never moves it."""
    latest = await latest_brief(session, brief.campaign_id, brief.company_id)
    if latest is None or latest.id != brief.id:
        return
    await session.execute(
        update(Campaign)
        .where(
            Campaign.id == brief.campaign_id,
            Campaign.company_id == brief.company_id,
            Campaign.status == CampaignStatus.BRIEF_UPLOADED.value,
        )
        .values(status=status.value, updated_at=utcnow())
    )


def _summary(event: ResultEvent) -> dict | None:
    """output.summary in contract form (camelCase, no nulls), or None when it is invalid."""
    try:
        summary = BriefSummary.model_validate((event.output or {}).get("summary"))
    except ValidationError as error:
        fields = sorted({".".join(map(str, item["loc"])) for item in error.errors()})
        log.warning("analysis_output_invalid", brief_id=event.task_id, fields=fields)
        return None
    return summary.model_dump(mode="json", by_alias=True, exclude_none=True)


async def get_analysis(session: AsyncSession, campaign_id: str, company_id: str) -> Brief:
    """Latest brief of the campaign with its analysis state; 404 when there is none."""
    await campaign_service.get_campaign_for_company(session, campaign_id, company_id)
    brief = await latest_brief(session, campaign_id, company_id)
    if brief is None:
        raise NotFoundError("No brief has been uploaded for this campaign.")
    return brief
