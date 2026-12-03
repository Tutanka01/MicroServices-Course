"""GET /metrics for Prometheus. Not under /api/v1, so the gateway never exposes it."""

from typing import Annotated

from fastapi import APIRouter, Depends, Response
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest
from sqlalchemy import func, select
from sqlalchemy.ext.asyncio import AsyncSession

from app.core.metrics import JOBS_BY_STATUS
from app.db.database import get_session
from app.db.models import Job
from app.domain.enums import JobStatus

router = APIRouter(tags=["operations"])


@router.get("/metrics", include_in_schema=False)
async def metrics(session: Annotated[AsyncSession, Depends(get_session)]) -> Response:
    # Job gauges come from the database, so both replicas report the same shared state.
    rows = await session.execute(select(Job.status, func.count()).group_by(Job.status))
    counts = dict(rows.all())
    for status in JobStatus:
        JOBS_BY_STATUS.labels(status.value).set(counts.get(status.value, 0))
    return Response(generate_latest(), media_type=CONTENT_TYPE_LATEST)
